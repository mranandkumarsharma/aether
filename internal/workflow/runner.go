package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"aether/internal/execution"
)

// Change moves a run, and optionally one of its steps, between states. It
// applies only if both are still as expected.
type Change struct {
	RunID    string
	RunFrom  RunState
	RunTo    RunState
	Error    string
	Position int // -1 changes no step.
	StepFrom StepState
	StepTo   StepState
	Prompt   string
	Output   string
}

// Store persists definitions and runs.
type Store interface {
	GetWorkflow(ctx context.Context, id string) (Definition, error)
	GetRun(ctx context.Context, id string) (Run, []RunStep, error)
	// ActiveRuns returns runs that the runner can advance.
	ActiveRuns(ctx context.Context) ([]Run, error)
	// StartStep atomically creates the step's execution and marks the step
	// running, so that a step can never be started twice.
	StartStep(ctx context.Context, runID string, position int, prompt string, s execution.Session, x execution.Execution) error
	Apply(ctx context.Context, c Change) error
	GetExecution(ctx context.Context, id string) (execution.Execution, error)
}

// Starter creates the records for a new execution without storing them.
type Starter interface {
	Prepare(ctx context.Context, agentID, input string) (execution.Session, execution.Execution, error)
}

type Runner struct {
	store    Store
	starter  Starter
	wakeWork func() // Tells the scheduler there is a queued execution.
	log      *slog.Logger
	wake     chan struct{}
}

func NewRunner(store Store, starter Starter, wakeWork func(), log *slog.Logger) *Runner {
	return &Runner{store: store, starter: starter, wakeWork: wakeWork, log: log, wake: make(chan struct{}, 1)}
}

// Wake asks the runner to look at runs now.
func (r *Runner) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run advances workflow runs until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
			r.log.Error("advance workflows", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-ticker.C:
		}
	}
}

// Tick advances every active run as far as it can without waiting.
func (r *Runner) Tick(ctx context.Context) error {
	runs, err := r.store.ActiveRuns(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, run := range runs {
		// A conflict means someone cancelled or decided in the meantime.
		if err := r.advance(ctx, run.ID); err != nil && !errors.Is(err, ErrConflict) {
			failures = append(failures, fmt.Errorf("run %s: %w", run.ID, err))
		}
	}
	return errors.Join(failures...)
}

func (r *Runner) advance(ctx context.Context, runID string) error {
	for {
		run, steps, err := r.store.GetRun(ctx, runID)
		if err != nil || run.State != RunRunning {
			return err
		}
		d, err := r.store.GetWorkflow(ctx, run.WorkflowID)
		if err != nil {
			return err
		}
		outputs := make(map[string]string)
		next := -1
		for i, s := range steps {
			if s.State != StepDone {
				next = i
				break
			}
			outputs[s.ID] = s.Output
		}
		if next < 0 {
			return r.store.Apply(ctx, Change{RunID: run.ID, RunFrom: RunRunning, RunTo: RunCompleted, Position: -1})
		}

		step := steps[next]
		change := Change{RunID: run.ID, RunFrom: RunRunning, RunTo: RunRunning, Position: next, StepFrom: step.State}
		fail := func(message string) error {
			change.RunTo, change.StepTo, change.Error = RunFailed, StepFailed, message
			return r.store.Apply(ctx, change)
		}
		switch {
		case step.State == StepPending && step.Type == StepApproval:
			prompt := render(d.Steps[next].Message, run.Input, outputs)
			if len(prompt) > maxPrompt {
				return fail("the question for step " + step.ID + " is too long")
			}
			change.RunTo, change.StepTo, change.Prompt = RunWaiting, StepWaiting, prompt
			return r.store.Apply(ctx, change)

		case step.State == StepPending:
			prompt := render(d.Steps[next].Input, run.Input, outputs)
			if len(prompt) > maxPrompt {
				return fail("the input for step " + step.ID + " is too long")
			}
			session, x, err := r.starter.Prepare(ctx, step.AgentID, prompt)
			if err != nil {
				return err
			}
			if err := r.store.StartStep(ctx, run.ID, next, prompt, session, x); err != nil {
				return err
			}
			r.wakeWork()
			return nil

		case step.State == StepRunning:
			x, err := r.store.GetExecution(ctx, step.ExecutionID)
			if err != nil {
				return err
			}
			switch x.State {
			case execution.StateCompleted:
				change.StepTo, change.Output = StepDone, x.Output
				if err := r.store.Apply(ctx, change); err != nil {
					return err
				}
			case execution.StateFailed, execution.StateCancelled:
				// Never retried: the step may already have changed something.
				return fail(fmt.Sprintf("step %s ended %s: %s", step.ID, x.State, x.Error))
			default:
				return nil // Running, or waiting for a person.
			}

		default:
			return fmt.Errorf("step %s is %s in a running workflow", step.ID, step.State)
		}
	}
}

// Decide answers the approval step a run is waiting on. The step is named so
// that an answer can never apply to a different question.
func Decide(ctx context.Context, store Store, runID, stepID string, approve bool) error {
	_, steps, err := store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	for _, s := range steps {
		if s.ID != stepID || s.State != StepWaiting {
			continue
		}
		c := Change{RunID: runID, RunFrom: RunWaiting, RunTo: RunRunning, Position: s.Position,
			StepFrom: StepWaiting, StepTo: StepDone, Output: "approved"}
		if !approve {
			c.RunTo, c.StepTo, c.Output, c.Error = RunCancelled, StepFailed, "", "step "+stepID+" was not approved"
		}
		return store.Apply(ctx, c)
	}
	return fmt.Errorf("%w: step %q is not waiting for approval", ErrConflict, stepID)
}

// Cancel ends a run. It returns the execution that was running, which the
// caller must cancel.
func Cancel(ctx context.Context, store Store, runID string) (executionID string, err error) {
	run, steps, err := store.GetRun(ctx, runID)
	if err != nil {
		return "", err
	}
	if run.State.Terminal() {
		return "", fmt.Errorf("%w: run is %s", ErrConflict, run.State)
	}
	for _, s := range steps {
		if s.State == StepRunning {
			executionID = s.ExecutionID
		}
	}
	return executionID, store.Apply(ctx, Change{RunID: runID, RunFrom: run.State, RunTo: RunCancelled, Position: -1})
}
