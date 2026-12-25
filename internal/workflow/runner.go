package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"aether/internal/execution"
	"aether/internal/id"
	"aether/internal/text"
)

// Advance is one atomic move of a run: its new state, the step records to
// write, and an execution to start. It applies only if the run is still in the
// state it was worked out from.
type Advance struct {
	RunID string
	// Version and From are what the run must still be.
	Version int
	From    RunState
	To      RunState
	// Error is why the run failed.
	Error  string
	Engine State
	// Write holds step records to insert, or to update if they exist.
	Write []RunStep
	// Starts are executions to create with the records.
	Starts []Start
	// Poke makes the run due at once: set for a move made for a person, such
	// as an answer. The runner sets its runs' next time after each visit.
	Poke bool
	// Child, if set, is a run to create with the records; Children are more,
	// for a parallel step.
	Child    *Run
	Children []Run
}

// Start is an execution to create.
type Start struct {
	Session   execution.Session
	Execution execution.Execution
}

// Store persists definitions and runs.
type Store interface {
	GetWorkflow(ctx context.Context, id string) (Definition, error)
	GetRun(ctx context.Context, id string) (Run, []RunStep, error)
	// ActiveRuns returns runs that the runner can advance.
	ActiveRuns(ctx context.Context) ([]Run, error)
	// DueRuns returns the runs to look at now, at most limit, soonest first.
	DueRuns(ctx context.Context, now time.Time, limit int) ([]Run, error)
	// SetDue sets when a run is next due after a visit, unless it was made due
	// since it was read (seen): the earliest wake of its steps, or hint.
	SetDue(ctx context.Context, runID string, seen int64, hint time.Time) error
	// WaitingRuns returns runs waiting for a person, which are held to their
	// limits but otherwise left alone.
	WaitingRuns(ctx context.Context) ([]Run, error)
	// Advance applies a move. It returns ErrConflict if the run has changed
	// since the move was worked out, and then nothing was written.
	Advance(ctx context.Context, a Advance) error
	// The timers of workflows.
	ListWorkflows(ctx context.Context) ([]Definition, error)
	// AheadInLine says whether a run of the workflow of a name, of any
	// version, started before the run given and has not finished.
	AheadInLine(ctx context.Context, workflowName string, run Run) (bool, error)
	// Unfinished counts the runs of the workflow of a name, of any version,
	// that have not finished and were not started by another run.
	Unfinished(ctx context.Context, workflowName string) (int, error)
	// Followers returns the current workflows whose switched-on after
	// trigger follows the workflow of a name.
	Followers(ctx context.Context, workflowName string) ([]Definition, error)
	CreateRun(ctx context.Context, run Run) error
	Timer(ctx context.Context, key string) (Timer, bool, error)
	StartTimer(ctx context.Context, key, spec string, next time.Time) error
	// RescheduleTimer records a schedule and when it fires next.
	RescheduleTimer(ctx context.Context, key, spec string, next time.Time) error
	ClaimTimer(ctx context.Context, key string, due, next time.Time) (bool, error)
	NoteTimerRun(ctx context.Context, key, runID string) error
	// LogTimer adds to a timer's history, keeping the latest few events.
	LogTimer(ctx context.Context, key string, e TimerEvent) error
	// TimerLog returns a timer's latest events, the newest first.
	TimerLog(ctx context.Context, key string, limit int) ([]TimerEvent, error)
	// The files each folder trigger has seen.
	FolderSeen(ctx context.Context, key string) ([]string, error)
	SetFolderSeen(ctx context.Context, key string, names []string) error
	Agents
	// CancelRun atomically cancels a run, the runs its workflow steps started
	// that are still going, and the executions they were running. It returns
	// the IDs of those executions.
	CancelRun(ctx context.Context, runID string) ([]string, error)
	GetExecution(ctx context.Context, id string) (execution.Execution, error)
	ListInvocations(ctx context.Context, executionID string) ([]execution.ToolInvocation, error)
	// RunTokens is the tokens used by the executions of a run's own steps.
	RunTokens(ctx context.Context, runID string) (int, error)
	// FailRun atomically fails a run that has not finished, with a reason,
	// cancels the runs its workflow steps started and their executions, and
	// creates the runs that follow its failure. It returns the IDs of the
	// executions cancelled, whose work the caller stops.
	FailRun(ctx context.Context, runID, reason string, followers ...Run) ([]string, error)
}

// Starter creates the records for a new execution without storing them.
type Starter interface {
	Prepare(ctx context.Context, agentID, input string) (execution.Session, execution.Execution, error)
	// PrepareTool is Prepare for an execution that makes one tool call.
	PrepareTool(ctx context.Context, agentID, tool, arguments string) (execution.Session, execution.Execution, error)
	// Holds reports whether an execution holds text from outside.
	Holds(ctx context.Context, executionID string) (bool, error)
}

type Runner struct {
	store    Store
	starter  Starter
	wakeWork func() // Tells the scheduler there is a queued execution.
	log      *slog.Logger
	wake     chan struct{}
	// now is the time; tests replace it.
	now func() time.Time
	// checked is when timers were last looked at.
	checked time.Time
	// trouble is the last problem each folder trigger had looking, so that one
	// is recorded once rather than at every look.
	trouble map[string]string
	// swept is when every active run was last read, the safety net under
	// due times.
	swept time.Time
	// wakeAt is the earliest time the run being visited asked to be looked at
	// again, apart from its steps' own wake times: a look at a page under way,
	// a time limit.
	wakeAt time.Time
	// programs keeps definitions and their compiled programs by workflow ID,
	// which never change: a version is a new ID.
	programMu sync.Mutex
	programs  map[string]compiled
	// poked is the poke count of the run being visited, as last read, and
	// visiting the run.
	poked    int64
	visiting Run
	// Look reads a web page as an agent may, for a wait_url step; without it
	// such a step fails. May be set only before Run.
	Look func(ctx context.Context, agentID, url string) (string, error)
	// looks holds the looks at pages under way or done but not yet taken, by
	// run and step record: a look never holds up the other runs.
	lookMu sync.Mutex
	looks  map[string]*look
	// FolderCheck, when set, says whether a folder may be watched, asked at
	// every look, such as against what an admin granted. May be set only
	// before Run.
	FolderCheck func(folder string) error
	// Stop, when set, interrupts the work of an execution already cancelled in
	// the store. May be set only before Run.
	Stop func(ctx context.Context, executionID string)
	// mail holds each mail trigger's look at the inbox that is under way, and
	// mailAgain when one that failed may look again.
	mail      map[string]*mailLook
	mailAgain map[string]time.Time
	// Mail, when set, gives the inbox's recent mail, newest first, whose
	// sender and subject contain from and subject. Only an admin's account
	// has it: a mail trigger of any other does nothing.
	Mail func(ctx context.Context, from, subject string) (Inbox, error)
}

// timerCheck is how often timers are looked at, which is often enough for
// timers that fire at most once a minute.
const timerCheck = 5 * time.Second

func NewRunner(store Store, starter Starter, wakeWork func(), log *slog.Logger) *Runner {
	return &Runner{store: store, starter: starter, wakeWork: wakeWork, log: log, wake: make(chan struct{}, 1), now: time.Now}
}

// UseClock sets where the runner gets the time, which sleeping steps wait on.
func (r *Runner) UseClock(now func() time.Time) { r.now = now }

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
	var failures []error
	if err := r.fireTimers(ctx); err != nil {
		failures = append(failures, err)
	}
	runs, err := r.dueRuns(ctx)
	if err != nil {
		return errors.Join(append(failures, err)...)
	}
	for _, run := range runs {
		if err := r.visit(ctx, run); err != nil {
			failures = append(failures, fmt.Errorf("run %s: %w", run.ID, err))
		}
	}
	return errors.Join(failures...)
}

// outputs reads the answers recorded in step records.
func outputs(rows []RunStep) func(int) (string, bool) {
	return func(position int) (string, bool) {
		for _, row := range rows {
			if row.Position == position && row.State == StepDone {
				return row.Output, true
			}
		}
		return "", false
	}
}

func (r *Runner) advance(ctx context.Context, runID string) error {
	run, rows, err := r.store.GetRun(ctx, runID)
	if err != nil || (run.State != RunRunning && run.State != RunWaiting) {
		return err
	}
	// What the visit saw includes every poke counted so far.
	r.poked, r.visiting = run.Poked, run
	d, p, err := r.program(ctx, run.WorkflowID)
	if err != nil {
		return err
	}
	// A run waiting for a person is held to its limits too.
	if reason, err := r.overLimit(ctx, d, run); err != nil || reason != "" {
		if err != nil {
			return err
		}
		return r.stopRun(ctx, run, reason)
	}
	if run.State == RunWaiting {
		return r.waitedTooLong(ctx, run, rows, d)
	}
	if run.State != RunRunning {
		return nil
	}
	// One at a time: a run that has not begun waits its turn.
	if waits, err := r.waitsInLine(ctx, d, run, rows); err != nil || waits {
		return err
	}
	st := p.Resume(run, rows)
	move := Advance{RunID: run.ID, Version: run.Version, From: RunRunning, To: RunRunning}
	now := r.now().UTC()
	end, wrote, err := r.moveCursor(ctx, run, p, &st, rows, &move, now, false)
	if err != nil {
		return err
	}
	if end != nil {
		return r.finish(ctx, move, st, *end)
	}
	if !wrote {
		return nil
	}
	move.Engine = st
	if err := r.store.Advance(ctx, move); err != nil {
		return err
	}
	if len(move.Starts) > 0 {
		r.wakeWork()
	}
	return nil
}

// moveCursor moves the cursor st holds: the run's own, or one of its lanes'
// swapped in. It settles the record the cursor waits for, then carries out
// steps until one must wait, adding what it writes and starts to move, which
// the caller commits once. It returns the cursor's end (done, or failed with
// no handler), or nil while it waits; wrote says move holds something new.
// With noNew it settles what is under way but starts nothing new, as a lane
// does once another lane has failed.
func (r *Runner) moveCursor(ctx context.Context, run Run, p *Program, st *State, rows []RunStep, move *Advance, now time.Time, noNew bool) (*Action, bool, error) {
	wrote := false
	if st.Open != nil && len(st.Lanes) > 0 {
		// A together step is open: its lanes move.
		end, changed, err := r.moveLanes(ctx, run, p, st, &rows, move, now)
		if err != nil || end != nil || st.Open != nil {
			return end, changed, err
		}
		wrote = true
	} else if st.Open != nil {
		// What the cursor was waiting for may have happened.
		row, found := find(rows, *st.Open)
		if !found {
			return nil, false, fmt.Errorf("the run's open step record %d is missing", *st.Open)
		}
		var settled, harmless bool
		var failure string
		var err error
		switch {
		case row.State == StepSleeping && row.Type == StepWaitURL:
			// A watch looks again until the page changes or time is up.
			if now.Before(row.WakeAt) {
				r.noteWake(row.WakeAt)
				return nil, false, nil
			}
			var changed bool
			if settled, failure, changed = r.lookAtPage(run.ID, &row, now); !settled && failure == "" {
				if !changed {
					// A look is under way: it wakes the runner, which must then
					// read this run although nothing was written.
					r.noteWake(now)
					return nil, false, nil
				}
				move.Write = append(move.Write, row)
				return nil, true, nil
			}
		case row.State == StepSleeping && row.Type == StepWaitFile:
			// A wait for a file looks again until the file is there or time is up.
			if now.Before(row.WakeAt) {
				r.noteWake(row.WakeAt)
				return nil, false, nil
			}
			if settled, failure = r.lookForFile(row, now); !settled && failure == "" {
				row.WakeAt = now.Add(fileLook)
				move.Write = append(move.Write, row)
				return nil, true, nil
			}
			if settled {
				row.Output = row.Prompt
			}
		case row.State == StepSleeping && usesAgent(row.Type):
			// A step that failed harmlessly waits to be tried again.
			if now.Before(row.WakeAt) {
				r.noteWake(row.WakeAt)
				return nil, false, nil
			}
			if !noNew {
				return nil, true, r.tryAgain(ctx, move, row)
			}
			failure = "not tried again: another lane failed"
		default:
			settled, failure, harmless, err = r.settle(ctx, &row, now)
			if err != nil || (!settled && failure == "") {
				if row.State == StepSleeping {
					r.noteWake(row.WakeAt)
				}
				return nil, false, err
			}
		}
		if settled && failure == "" {
			row.Output, failure = p.Shape(st, row.ID, row.Output)
		}
		if settled && failure == "" && row.Type == StepWorkflow {
			if failure, err = r.takeBack(ctx, p, st, row); err != nil {
				return nil, false, err
			}
		}
		if retry, ok := p.RetryPolicy(row.ID); failure != "" && harmless && ok && st.Retries < retry.Max && !noNew {
			st.Retries++
			row.State, row.WakeAt = StepSleeping, now.Add(retry.Pause())
			row.Error = fmt.Sprintf("try %d of %d failed, trying again: %s", st.Retries, retry.Max+1, failure)
			move.Write = append(move.Write, row)
			return nil, true, nil
		}
		wrote = true
		if failure != "" {
			row.State, row.Error = StepFailed, failure
			move.Write = append(move.Write, row)
			if a, stop := p.Fail(st, row.ID, failure); stop {
				return &a, true, nil
			}
		} else {
			row.State = StepDone
			move.Write = append(move.Write, row)
			p.Settle(st, row.ID, row.Position)
		}
		rows = replace(rows, row)
	}
	if noNew {
		return nil, wrote, nil
	}

	for {
		action := p.Next(st, Env{Input: run.Input, Now: now, Output: outputs(rows)})
		switch action.Kind {
		case ActionDone, ActionFail:
			return &action, true, nil
		}
		end, _, err := r.begin(ctx, run, p, st, action, move, &rows, now)
		// Lanes that are over at once let the cursor go straight on.
		if err != nil || end != nil || st.Open != nil {
			return end, true, err
		}
	}
}

// begin makes the record of the step an action is for, and what it starts.
func (r *Runner) begin(ctx context.Context, run Run, p *Program, st *State, action Action, move *Advance, rows *[]RunStep, now time.Time) (*Action, bool, error) {
	row := RunStep{
		Position: action.Position, ID: action.StepID, Type: action.Type, AgentID: action.AgentID,
		Prompt: action.Text, Block: action.Label, State: StepRunning,
	}
	// failNow fails a step that could not start, as any other would.
	failNow := func(why string) (*Action, bool, error) {
		row.State, row.Error = StepFailed, why
		move.Write = append(move.Write, row)
		if a, stop := p.Fail(st, row.ID, row.Error); stop {
			return &a, true, nil
		}
		return nil, true, nil
	}
	switch action.Kind {
	case ActionAgent:
		session, x, err := r.starter.Prepare(ctx, action.AgentID, action.Text)
		if err != nil {
			return nil, false, err
		}
		// Its prompt may carry what an earlier step read from outside. A run
		// that this same move starts, for another lane, has read nothing yet.
		seen := map[string]bool{}
		for _, child := range move.Children {
			seen[child.ID] = true
		}
		if x.Held, err = r.holdsOutside(ctx, run, *rows, seen); err != nil {
			return nil, false, err
		}
		row.ExecutionID = x.ID
		move.Starts = append(move.Starts, Start{Session: session, Execution: x})
	case ActionTool:
		session, x, err := r.starter.PrepareTool(ctx, action.AgentID, action.Tool, action.Text)
		if err != nil {
			return nil, false, err
		}
		row.ExecutionID, row.Prompt = x.ID, action.Tool+" "+action.Text
		move.Starts = append(move.Starts, Start{Session: session, Execution: x})
	case ActionWorkflow:
		child, err := r.childRun(ctx, run, action)
		if errors.Is(err, ErrInvalid) {
			return failNow(strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
		}
		if err != nil {
			return nil, false, err
		}
		row.ChildRunID = child.ID
		move.Children = append(move.Children, child)
	case ActionParallel:
		var ids []string
		var children []Run
		for _, b := range action.Branches {
			child, err := r.childRun(ctx, run, Action{Workflow: b.Workflow, Text: b.Input})
			if errors.Is(err, ErrInvalid) {
				return failNow(strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
			}
			if err != nil {
				return nil, false, err
			}
			ids = append(ids, child.ID)
			children = append(children, child)
		}
		row.ChildRunID = strings.Join(ids, ",")
		move.Children = append(move.Children, children...)
	case ActionApproval:
		// A person decides on this text, so nothing in it may be hidden. A
		// time limit, if any, is when it stops waiting.
		row.State, row.Prompt, row.WakeAt = StepWaiting, text.Reveal(action.Text), action.Until
		if action.Watch != "" {
			row.Output = action.Watch
		}
		move.To = RunWaiting
	case ActionSleep:
		row.State, row.WakeAt, row.Prompt = StepSleeping, action.Until, ""
	case ActionWaitFile:
		// It looks at once; the time limit is kept in the output meanwhile.
		row.State, row.WakeAt, row.Prompt, row.Output = StepSleeping, now, action.Text, action.Until.Format(time.RFC3339Nano)
	case ActionLanes:
		// The lanes begin at once, each from its first step.
		p.StartLanes(st, action.StepID)
		move.Write = append(move.Write, row)
		*rows = replace(*rows, row)
		end, _, err := r.moveLanes(ctx, run, p, st, rows, move, now)
		return end, true, err
	}
	move.Write = append(move.Write, row)
	return nil, true, nil
}

// moveLanes moves each lane of the open together step that is not over. Once
// a lane fails, the others start nothing new: each ends when what it has under
// way does. When every lane is over, the together step settles: done, or
// failed with the first lane's reason. It returns the run's end if that
// failure is not handled; rows has the run's records, and gets the step's.
func (r *Runner) moveLanes(ctx context.Context, run Run, p *Program, st *State, rows *[]RunStep, move *Advance, now time.Time) (*Action, bool, error) {
	wrote, failed := false, ""
	for _, l := range st.Lanes {
		if l.Failure != "" && failed == "" {
			failed = "in lane " + l.ID + ", " + l.Failure
		}
	}
	for i := range st.Lanes {
		l := &st.Lanes[i]
		if l.Over {
			continue
		}
		in := st.InLane(*l)
		end, changed, err := r.moveCursor(ctx, run, p, &in, *rows, move, now, failed != "")
		if err != nil {
			return nil, false, err
		}
		st.TakeLane(l, in)
		// What a lane wrote is there for the next lane and the steps after.
		for _, w := range move.Write {
			*rows = replace(*rows, w)
		}
		wrote = wrote || changed
		switch {
		case end != nil:
			l.Over, wrote = true, true
			if end.Kind == ActionFail {
				l.Failure = end.Text
				if failed == "" {
					failed = "in lane " + l.ID + ", " + l.Failure
				}
			}
		case failed != "" && l.Open == nil:
			l.Over, l.Failure, wrote = true, "stopped: another lane failed", true
		}
	}
	for _, l := range st.Lanes {
		if !l.Over {
			return nil, wrote, nil
		}
	}
	// Every lane is over: the together step settles.
	row, found := find(*rows, *st.Open)
	if !found {
		return nil, false, fmt.Errorf("the run's open step record %d is missing", *st.Open)
	}
	st.Lanes = nil
	if failed != "" {
		row.State, row.Error = StepFailed, failed
		move.Write = append(move.Write, row)
		*rows = replace(*rows, row)
		if a, stop := p.Fail(st, row.ID, failed); stop {
			return &a, true, nil
		}
		return nil, true, nil
	}
	row.State, row.Output = StepDone, "every lane is done"
	move.Write = append(move.Write, row)
	*rows = replace(*rows, row)
	p.Settle(st, row.ID, row.Position)
	return nil, true, nil
}

// childRun builds the run a workflow step starts, of the newest version of the
// workflow it names. A problem with the step's own workflow is ErrInvalid.
func (r *Runner) childRun(ctx context.Context, parent Run, a Action) (Run, error) {
	if parent.Depth+1 > maxSubDepth {
		return Run{}, fmt.Errorf("%w: workflows may be run inside one another only %d deep", ErrInvalid, maxSubDepth)
	}
	all, err := r.store.ListWorkflows(ctx)
	if err != nil {
		return Run{}, err
	}
	for _, d := range all {
		if d.Name != a.Workflow {
			continue
		}
		child, err := StartRun(ctx, r.store, d, a.Text)
		if err != nil {
			return Run{}, err
		}
		child.ParentRunID, child.Depth = parent.ID, parent.Depth+1
		prog := Compile(d)
		for name, value := range a.With {
			if err := prog.Give(&child.Engine, name, value); err != nil {
				return Run{}, fmt.Errorf("%w: %v", ErrInvalid, err)
			}
		}
		return child, nil
	}
	return Run{}, fmt.Errorf("%w: no workflow named %q", ErrInvalid, a.Workflow)
}

// takeBack copies the variables a workflow step asks for from the run it
// started into this run's state. It returns why the step fails, if it does.
func (r *Runner) takeBack(ctx context.Context, p *Program, st *State, row RunStep) (string, error) {
	names := p.steps[row.ID].Returns
	if len(names) == 0 {
		return "", nil
	}
	child, _, err := r.store.GetRun(ctx, row.ChildRunID)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		value, ok := child.Engine.Vars[name]
		if !ok {
			return fmt.Sprintf("the workflow did not set %q", name), nil
		}
		if err := st.set(name, value); err != nil {
			return err.Error(), nil
		}
	}
	return "", nil
}

// result is what a finished run answered: the output of its last agent, tool,
// or workflow step.
func result(rows []RunStep) string {
	for i := len(rows) - 1; i >= 0; i-- {
		if t := rows[i].Type; rows[i].State == StepDone && (usesAgent(t) || t == StepWorkflow || t == StepParallel) {
			return rows[i].Output
		}
	}
	return ""
}

// finish ends the run, well or badly.
func (r *Runner) finish(ctx context.Context, move Advance, st State, a Action) error {
	move.Engine, move.To = st, RunCompleted
	if a.Kind == ActionFail {
		move.To, move.Error = RunFailed, a.Text
		move.Engine.Failed = a.StepID
	}
	// Workflows that follow this one start in the same transaction, so that
	// none is lost if Aether stops in between.
	if err := r.follow(ctx, &move); err != nil {
		return err
	}
	return r.store.Advance(ctx, move)
}

// follow adds to a move that ends the run being visited the runs that follow it.
func (r *Runner) follow(ctx context.Context, move *Advance) error {
	followers, err := r.followers(ctx, *move)
	if err != nil {
		return err
	}
	move.Children = append(move.Children, followers...)
	return nil
}

// stopRun fails the run being visited, such as one over a limit, with
// everything it has going, and starts what follows its failure.
func (r *Runner) stopRun(ctx context.Context, run Run, reason string) error {
	followers, err := r.followers(ctx, Advance{RunID: run.ID, To: RunFailed})
	if err != nil {
		return err
	}
	return r.failRun(ctx, run.ID, reason, followers...)
}

// failRun fails a run and interrupts the work it had going.
func (r *Runner) failRun(ctx context.Context, runID, reason string, followers ...Run) error {
	stopped, err := r.store.FailRun(ctx, runID, reason, followers...)
	if err != nil || r.Stop == nil {
		return err
	}
	for _, id := range stopped {
		r.Stop(ctx, id)
	}
	return nil
}

// followers are the runs that after triggers start when this run ends: of
// every workflow whose switched-on after trigger names this one's, for how it
// ended. Each is given this run's last answer. A chain stops at maxSubDepth,
// so that workflows following each other cannot go on for ever.
func (r *Runner) followers(ctx context.Context, move Advance) ([]Run, error) {
	d, _, err := r.program(ctx, r.visiting.WorkflowID)
	if err != nil {
		return nil, err
	}
	all, err := r.store.Followers(ctx, d.Name)
	if err != nil || len(all) == 0 {
		// Most workflows have no follower: the run is not read again.
		return nil, err
	}
	run, rows, err := r.store.GetRun(ctx, move.RunID)
	if err != nil {
		return nil, err
	}
	for _, row := range move.Write {
		rows = replace(rows, row)
	}
	// A run may end with no answer, as one that failed at its first step does.
	input := result(rows)
	if strings.TrimSpace(input) == "" {
		input = "the workflow " + d.Name + " ended with no answer"
	}
	var out []Run
	for _, other := range all {
		for _, t := range other.Triggers {
			if t.Type != TriggerAfter || !t.Enabled || t.Workflow != d.Name || !t.follows(move.To) {
				continue
			}
			if run.Depth+1 > maxSubDepth {
				r.log.Info("an after trigger did not start a run: the chain is too long", "workflow", other.Name, "after", d.Name)
				continue
			}
			next, err := StartRun(ctx, r.store, other, input)
			if err != nil {
				r.log.Error("an after trigger could not start a run", "workflow", other.Name, "error", err)
				continue
			}
			next.TriggerID, next.Depth = t.ID, run.Depth+1
			out = append(out, next)
		}
	}
	return out, nil
}

// overLimit says why a run must stop, if it has gone over a limit.
func (r *Runner) overLimit(ctx context.Context, d Definition, run Run) (string, error) {
	if m := d.Limits.MaxMinutes; m > 0 && r.now().Sub(run.CreatedAt) > time.Duration(m)*time.Minute {
		return fmt.Sprintf("the run was stopped after %d minutes, the limit for this workflow", m), nil
	}
	if limit := d.Limits.MaxTokens; limit > 0 {
		used, err := r.store.RunTokens(ctx, run.ID)
		if err != nil {
			return "", err
		}
		if used >= limit {
			return fmt.Sprintf("the run was stopped after using %d tokens, over the limit of %d for this workflow", used, limit), nil
		}
	}
	return "", nil
}

// tryAgain starts a new execution for a step whose pause is over. The step's
// record keeps its place and takes the new execution.
func (r *Runner) tryAgain(ctx context.Context, move *Advance, row RunStep) error {
	var session execution.Session
	var x execution.Execution
	last, err := r.store.GetExecution(ctx, row.ExecutionID)
	if err != nil {
		return err
	}
	if row.Type == StepTool {
		tool, args, _ := strings.Cut(row.Prompt, " ")
		session, x, err = r.starter.PrepareTool(ctx, row.AgentID, tool, args)
	} else {
		session, x, err = r.starter.Prepare(ctx, row.AgentID, row.Prompt)
	}
	if err != nil {
		return err
	}
	// The same prompt holds the same text from outside.
	x.Held = last.Held
	row.State, row.WakeAt, row.Error, row.ExecutionID = StepRunning, time.Time{}, "", x.ID
	move.Write = append(move.Write, row)
	move.Starts = append(move.Starts, Start{Session: session, Execution: x})
	return nil
}

// settle looks at the step record the run waits for. It says whether the step
// has finished, and if it failed, why. A failure is harmless if the step ended
// in failure, not by being cancelled or left uncertain, and made no tool call
// that was not read-only, so doing it again repeats no side effect.
func (r *Runner) settle(ctx context.Context, row *RunStep, now time.Time) (settled bool, failure string, harmless bool, err error) {
	switch row.State {
	case StepRunning:
		if row.Type == StepParallel {
			return r.settleParallel(ctx, row)
		}
		if row.Type == StepWorkflow {
			child, rows, err := r.store.GetRun(ctx, row.ChildRunID)
			if err != nil {
				return false, "", false, err
			}
			switch child.State {
			case RunCompleted:
				row.Output = result(rows)
				return true, "", false, nil
			case RunFailed, RunCancelled:
				return false, fmt.Sprintf("the workflow ended %s: %s", child.State, child.Error), false, nil
			}
			return false, "", false, nil
		}
		x, err := r.store.GetExecution(ctx, row.ExecutionID)
		if err != nil {
			return false, "", false, err
		}
		switch x.State {
		case execution.StateCompleted:
			row.Output = x.Output
			return true, "", false, nil
		case execution.StateFailed, execution.StateCancelled:
			harmless := false
			if x.State == execution.StateFailed {
				if harmless, err = r.changedNothing(ctx, x.ID); err != nil {
					return false, "", false, err
				}
			}
			return false, fmt.Sprintf("ended %s: %s", x.State, x.Error), harmless, nil
		}
	case StepSleeping:
		return !now.Before(row.WakeAt), "", false, nil
	}
	return false, "", false, nil
}

// changedNothing says whether an execution made no tool call that was not
// read-only and might have taken effect. A call that was only requested never
// began. Anything else, including a denied or failed call, counts as a change.
func (r *Runner) changedNothing(ctx context.Context, executionID string) (bool, error) {
	calls, err := r.store.ListInvocations(ctx, executionID)
	if err != nil {
		return false, fmt.Errorf("read tool calls: %w", err)
	}
	for _, c := range calls {
		if !c.ReadOnly && c.State != execution.InvocationRequested {
			return false, nil
		}
	}
	return true, nil
}

func find(rows []RunStep, position int) (RunStep, bool) {
	for _, row := range rows {
		if row.Position == position {
			return row, true
		}
	}
	return RunStep{}, false
}

func replace(rows []RunStep, row RunStep) []RunStep {
	out := append([]RunStep(nil), rows...)
	for i := range out {
		if out[i].Position == row.Position {
			out[i] = row
			return out
		}
	}
	return append(out, row)
}

// Decide answers the approval step a run is waiting on. The step is named so
// that an answer can never apply to a different question. A denial fails the
// step, which a handler may catch; without one, it cancels the run.
func Decide(ctx context.Context, store Store, runID, stepID string, approve bool) error {
	run, rows, err := store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	return decide(ctx, store, stepID, approve, "not approved", run, rows)
}

// decide approves or denies the approval step a run waits on; why is what a
// denial records.
func decide(ctx context.Context, store Store, stepID string, approve bool, why string, run Run, rows []RunStep) error {
	if run.State != RunWaiting {
		return fmt.Errorf("%w: run is %s", ErrConflict, run.State)
	}
	d, err := store.GetWorkflow(ctx, run.WorkflowID)
	if err != nil {
		return err
	}
	p := Compile(d)
	st := p.Resume(run, rows)
	for _, row := range rows {
		if row.ID != stepID || row.State != StepWaiting {
			continue
		}
		if row.Type == StepAsk {
			return fmt.Errorf("%w: step %q asks a question; answer it instead", ErrConflict, stepID)
		}
		move := Advance{RunID: run.ID, Version: run.Version, From: RunWaiting, To: RunRunning, Poke: true}
		if approve && row.Type == StepWaitURL {
			// The watch begins: the runner looks at once, and its first look
			// sets when the watch ends, by the runner's clock.
			row.State, row.WakeAt = StepSleeping, time.Time{}
		} else if approve {
			row.State, row.Output = StepDone, "approved"
			p.Settle(&st, stepID, row.Position)
		} else if p.Denied(&st, stepID, row.Position) {
			// Its "if denied" steps run, and the run goes on.
			row.State, row.Output, row.Error = StepDone, "denied", ""
			if why != "not approved" {
				row.Error = why
			}
		} else {
			row.State, row.Error = StepFailed, why
			// A handler, if any, takes over. Without one, a person said no.
			if _, unhandled := p.Fail(&st, stepID, why); unhandled {
				move.To, move.Error = RunCancelled, "step "+stepID+" was not approved"
				if why != "not approved" {
					move.Error = "step " + stepID + ": " + why
				}
			}
		}
		move.Write, move.Engine = []RunStep{row}, st
		return store.Advance(ctx, move)
	}
	return fmt.Errorf("%w: step %q is not waiting for approval", ErrConflict, stepID)
}

// Answer gives a person's answer to the ask step a run is waiting on. The
// answer becomes the step's variable and its output, and the run goes on. With
// options, the answer must be one of them.
func Answer(ctx context.Context, store Store, runID, stepID, answer string) error {
	answer = strings.TrimSpace(answer)
	if answer == "" || len(answer) > maxAnswer {
		return fmt.Errorf("%w: an answer is 1 to %d characters", ErrInvalid, maxAnswer)
	}
	run, rows, err := store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.State != RunWaiting {
		return fmt.Errorf("%w: run is %s", ErrConflict, run.State)
	}
	d, err := store.GetWorkflow(ctx, run.WorkflowID)
	if err != nil {
		return err
	}
	s, found := d.Step(stepID)
	if !found || s.Type != StepAsk {
		return fmt.Errorf("%w: step %q does not ask a question", ErrConflict, stepID)
	}
	if len(s.Options) > 0 && !slices.Contains(s.Options, answer) {
		return fmt.Errorf("%w: the answer must be one of: %s", ErrInvalid, strings.Join(s.Options, ", "))
	}
	p := Compile(d)
	st := p.Resume(run, rows)
	for _, row := range rows {
		if row.ID != stepID || row.State != StepWaiting {
			continue
		}
		if err := st.set(s.Name, mustJSON(answer)); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		row.State, row.Output = StepDone, answer
		p.Settle(&st, stepID, row.Position)
		return store.Advance(ctx, Advance{RunID: runID, Version: run.Version, From: RunWaiting, To: RunRunning, Poke: true,
			Write: []RunStep{row}, Engine: st})
	}
	return fmt.Errorf("%w: step %q is not waiting for an answer", ErrConflict, stepID)
}

// StartRun builds a run, fixing which agent version each step uses.
func StartRun(ctx context.Context, agents Agents, d Definition, input string) (Run, error) {
	if strings.TrimSpace(input) == "" || len(input) > maxRunsInput {
		return Run{}, fmt.Errorf("%w: input is required", ErrInvalid)
	}
	pinned, err := resolveAgents(ctx, agents, d)
	if err != nil {
		return Run{}, err
	}
	now := time.Now().UTC()
	return Run{
		ID: id.New("run"), WorkflowID: d.ID, State: RunRunning, Input: input, CreatedAt: now, UpdatedAt: now,
		Engine: Compile(d).Initial(pinned),
	}, nil
}

// fireTimers starts a run for each enabled timer that is due, and for each new
// file in a watched folder.
//
// A timer that was off, or new, begins counting from now. One due while its
// last run is still going waits for the next time. A start is claimed before it
// is made, so a crash can lose a start but never repeat one.
func (r *Runner) fireTimers(ctx context.Context) error {
	now := r.now().UTC()
	if now.Sub(r.checked) < timerCheck {
		return nil
	}
	r.checked = now
	defs, err := r.store.ListWorkflows(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, d := range defs {
		for _, t := range d.Triggers {
			var err error
			switch {
			case t.Type == TriggerTimer && !t.Enabled:
				err = r.switchedOff(ctx, d, t)
			case t.Type == TriggerTimer:
				err = r.fire(ctx, d, t, now)
			case t.Type == TriggerFolder:
				err = r.watch(ctx, d, t, now)
			case t.Type == TriggerMail:
				err = r.watchMail(ctx, d, t, now)
			}
			if err != nil {
				failures = append(failures, fmt.Errorf("trigger %s of %s: %w", t.ID, d.Name, err))
			}
		}
	}
	return errors.Join(failures...)
}

// switchedOff marks a timer that is off, so that switching it on again counts
// from then, and does not run it at once for a time that passed meanwhile.
func (r *Runner) switchedOff(ctx context.Context, d Definition, t Trigger) error {
	key := TimerKey(d.Name, t.ID)
	timer, found, err := r.store.Timer(ctx, key)
	if err != nil || !found || timer.Spec == triggerOff {
		return err
	}
	return r.store.RescheduleTimer(ctx, key, triggerOff, timer.Next)
}

func (r *Runner) fire(ctx context.Context, d Definition, t Trigger, now time.Time) error {
	key := TimerKey(d.Name, t.ID)
	next := t.Next(now)
	timer, found, err := r.store.Timer(ctx, key)
	if err != nil {
		return err
	}
	if !found {
		return r.store.StartTimer(ctx, key, t.Spec(), next)
	}
	// A schedule that was changed starts counting again from now. A timer from
	// before schedules were recorded keeps its time and takes the schedule.
	if timer.Spec != t.Spec() {
		if timer.Spec == "" {
			next = timer.Next
		}
		return r.store.RescheduleTimer(ctx, key, t.Spec(), next)
	}
	if now.Before(timer.Next) {
		return nil
	}
	won, err := r.store.ClaimTimer(ctx, key, timer.Next, next)
	if err != nil || !won {
		return err
	}
	// A time long past was missed while Aether was not running; such a timer
	// waits for its next time instead.
	if t.Missed == "skip" && now.Sub(timer.Next) > missedAfter {
		r.note(ctx, key, TimerEvent{At: now, Outcome: TimerSkipped,
			Detail: "missed " + timer.Next.Local().Format("Mon 2 Jan 15:04") + " while Aether was not running"})
		return nil
	}
	if timer.LastRun != "" {
		last, _, err := r.store.GetRun(ctx, timer.LastRun)
		if err == nil && !last.State.Terminal() {
			r.log.Info("a timer waits for its last run", "workflow", d.Name, "run", last.ID)
			r.note(ctx, key, TimerEvent{At: now, Outcome: TimerSkipped, RunID: last.ID, Detail: "the last run was still going"})
			return nil
		}
	}
	run, err := StartRun(ctx, r.store, d, t.RunInput())
	if err == nil {
		run.TriggerID = t.ID
		err = r.store.CreateRun(ctx, run)
	}
	if err != nil {
		r.note(ctx, key, TimerEvent{At: now, Outcome: TimerFailed, Detail: truncate(err.Error(), 300)})
		return err
	}
	r.log.Info("a timer started a run", "workflow", d.Name, "run", run.ID)
	r.note(ctx, key, TimerEvent{At: now, Outcome: TimerStarted, RunID: run.ID})
	return r.store.NoteTimerRun(ctx, key, run.ID)
}

// note adds to a timer's history. Failing to is logged, not fatal: the history
// is for people, and must not stop a timer.
func (r *Runner) note(ctx context.Context, key string, e TimerEvent) {
	if err := r.store.LogTimer(ctx, key, e); err != nil {
		r.log.Warn("could not record what a timer did", "timer", key, "error", err)
	}
}

// settleParallel looks at every run a parallel step started. When all are
// done, the step's answer is their answers as a JSON list, in branch order.
// When one failed, the others are stopped and the step fails.
func (r *Runner) settleParallel(ctx context.Context, row *RunStep) (bool, string, bool, error) {
	ids := row.ChildRuns()
	answers := make([]string, len(ids))
	finishedAll := true
	for i, id := range ids {
		child, rows, err := r.store.GetRun(ctx, id)
		if err != nil {
			return false, "", false, err
		}
		switch child.State {
		case RunCompleted:
			answers[i] = result(rows)
		case RunFailed, RunCancelled:
			for _, other := range ids {
				if other == id {
					continue
				}
				if err := r.failRun(ctx, other, "another branch of the parallel step ended"); err != nil && !errors.Is(err, ErrConflict) {
					return false, "", false, err
				}
			}
			return false, fmt.Sprintf("branch %d ended %s: %s", i+1, child.State, child.Error), false, nil
		default:
			finishedAll = false
		}
	}
	if !finishedAll {
		return false, "", false, nil
	}
	out, err := json.Marshal(answers)
	if err != nil {
		return false, "", false, err
	}
	row.Output = string(out)
	return true, "", false, nil
}

// noteWake remembers that a sleeping step is due at t.
func (r *Runner) noteWake(t time.Time) {
	if r.wakeAt.IsZero() || t.Before(r.wakeAt) {
		r.wakeAt = t
	}
}

// missedAfter is how late a timer may fire and still count as on time: a
// look at timers comes every few seconds.
const missedAfter = time.Minute

// fileLook is how often a wait for a file looks.
const fileLook = 3 * time.Second

// lookForFile says whether the file a wait is for is there, or why the wait
// fails: its time is up, or the folder may not be watched by this account.
func (r *Runner) lookForFile(row RunStep, now time.Time) (bool, string) {
	path := row.Prompt
	if r.FolderCheck != nil {
		if err := r.FolderCheck(filepath.Dir(path)); err != nil {
			return false, err.Error()
		}
	}
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return true, ""
	}
	if until, err := time.Parse(time.RFC3339Nano, row.Output); err == nil && !now.Before(until) {
		return false, "no file came at " + path + " in time"
	}
	return false, ""
}

// waitedTooLong ends the wait of an approval or a question whose time limit
// has passed: an approval counts as denied; a question takes its default
// answer, or fails, which an error handler may catch.
func (r *Runner) waitedTooLong(ctx context.Context, run Run, rows []RunStep, d Definition) error {
	now := r.now()
	for _, row := range rows {
		if row.State != StepWaiting || row.WakeAt.IsZero() {
			continue
		}
		if now.Before(row.WakeAt) {
			r.noteWake(row.WakeAt)
			return nil
		}
		s, found := d.Step(row.ID)
		if !found {
			return nil
		}
		var err error
		switch {
		case s.Type == StepApproval:
			err = decide(ctx, r.store, row.ID, false, "no decision in time", run, rows)
		case s.Value != "":
			err = Answer(ctx, r.store, run.ID, row.ID, s.Value)
			// One that cannot be taken, such as for want of room, ends the
			// wait too: it would not fit the next time either.
			if errors.Is(err, ErrInvalid) {
				err = r.unanswered(ctx, run, rows, row, d, "no answer in time, and the default could not be taken: "+
					strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
			}
		default:
			err = r.unanswered(ctx, run, rows, row, d, "no answer in time")
		}
		if errors.Is(err, ErrConflict) {
			return nil // someone answered meanwhile
		}
		return err
	}
	return nil
}

// unanswered fails the ask step a run waits on.
func (r *Runner) unanswered(ctx context.Context, run Run, rows []RunStep, row RunStep, d Definition, why string) error {
	p := Compile(d)
	st := p.Resume(run, rows)
	row.State, row.Error = StepFailed, why
	move := Advance{RunID: run.ID, Version: run.Version, From: RunWaiting, To: RunRunning, Write: []RunStep{row}, Poke: true}
	a, stop := p.Fail(&st, row.ID, row.Error)
	if stop {
		return r.finish(ctx, move, st, a)
	}
	move.Engine = st
	return r.store.Advance(ctx, move)
}

// RunAgain continues a failed run from the step it failed at: that step runs
// again, with what the steps before it did kept, and the failed try stays in
// the run's history. It is for a run that failed at a step of its own, such as
// after fixing what the step needed; a run stopped over a limit, or failed
// anywhere else, is started afresh instead.
func RunAgain(ctx context.Context, store Store, runID string) error {
	run, _, err := store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.State != RunFailed {
		return fmt.Errorf("%w: only a failed run can be run again, and this one is %s", ErrConflict, run.State)
	}
	d, err := store.GetWorkflow(ctx, run.WorkflowID)
	if err != nil {
		return err
	}
	p := Compile(d)
	st := run.Engine
	failed := st.Failed
	if failed == "" || len(st.Stack) == 0 {
		return fmt.Errorf("%w: this run did not fail at one of its steps, or its steps were undone; start a new run", ErrConflict)
	}
	if d.Limits.OneAtATime && run.ParentRunID == "" {
		if n, err := store.Unfinished(ctx, d.Name); err != nil {
			return err
		} else if n > 0 {
			return fmt.Errorf("%w: this workflow runs one at a time, and another run of it has not finished", ErrConflict)
		}
	}
	// The step failed just after it was taken from its block: step back.
	top := &st.Stack[len(st.Stack)-1]
	block := p.blocks[top.Block]
	if top.Block != p.where[failed] || top.At < 1 || top.At > len(block) || block[top.At-1].ID != failed {
		return fmt.Errorf("%w: this run cannot go on from %s; start a new run", ErrConflict, failed)
	}
	top.At--
	st.Failed, st.Open, st.Retries, st.Work, st.Lanes = "", nil, 0, 0, nil
	return store.Advance(ctx, Advance{RunID: run.ID, Version: run.Version, From: RunFailed, To: RunRunning, Engine: st, Poke: true})
}

// waitsInLine says whether a run of a one-at-a-time workflow has not begun and
// an earlier run of it has not finished.
func (r *Runner) waitsInLine(ctx context.Context, d Definition, run Run, rows []RunStep) (bool, error) {
	if !d.Limits.OneAtATime || len(rows) > 0 || run.ParentRunID != "" {
		return false, nil
	}
	return r.store.AheadInLine(ctx, d.Name, run)
}

// Queued says whether a run is waiting its turn behind an earlier one.
func Queued(ctx context.Context, store Store, run Run) (bool, error) {
	if run.State != RunRunning || run.ParentRunID != "" {
		return false, nil
	}
	_, rows, err := store.GetRun(ctx, run.ID)
	if err != nil || len(rows) > 0 {
		return false, err
	}
	d, err := store.GetWorkflow(ctx, run.WorkflowID)
	if err != nil || !d.Limits.OneAtATime {
		return false, err
	}
	return store.AheadInLine(ctx, d.Name, run)
}

// look is one look at a page.
type look struct {
	done bool
	text string
	err  error
}

// lookAtPage takes the result of the last look at a watched page, or starts
// one in the background. It says whether the watch is over (the page changed,
// or shows its text), why it failed (time is up), and whether row changed and
// must be written (a look with nothing new, for the next).
func (r *Runner) lookAtPage(runID string, row *RunStep, now time.Time) (settled bool, failure string, wrote bool) {
	var w Watch
	if err := json.Unmarshal([]byte(row.Output), &w); err != nil {
		return false, "the watch could not be read", false
	}
	if r.Look == nil {
		return false, "web pages cannot be read here", false
	}
	key := runID + "/" + strconv.Itoa(row.Position)
	r.lookMu.Lock()
	if r.looks == nil {
		r.looks = map[string]*look{}
	}
	l, found := r.looks[key]
	if !found {
		l = &look{}
		r.looks[key] = l
		agentID, address := row.AgentID, w.URL
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			text, err := r.Look(ctx, agentID, address)
			r.lookMu.Lock()
			l.done, l.text, l.err = true, text, err
			r.lookMu.Unlock()
			r.Wake()
		}()
	}
	done, text, err := l.done, l.text, l.err
	if done {
		delete(r.looks, key)
	}
	r.lookMu.Unlock()
	if !done {
		return false, "", false
	}
	if w.Until.IsZero() {
		length, _ := time.ParseDuration(w.For)
		w.Until = now.Add(length)
	}
	sum := sha256.Sum256([]byte(text))
	seen := hex.EncodeToString(sum[:8])
	switch {
	case err == nil && w.Contains != "" && strings.Contains(text, w.Contains),
		err == nil && w.Contains == "" && w.Seen != "" && seen != w.Seen:
		row.Output, row.Error = clip(text, 16000), ""
		return true, "", true
	case !w.Until.IsZero() && !now.Before(w.Until):
		if w.Contains != "" {
			return false, "the page did not show " + strconv.Quote(w.Contains) + " in time", true
		}
		return false, "the page did not change in time", true
	}
	// Nothing yet: keep what was seen, say why a look failed, look again later.
	row.Error = ""
	if err != nil {
		row.Error = "the last look failed: " + err.Error()
	} else if w.Seen == "" || w.Contains == "" {
		w.Seen = seen
	}
	every, _ := time.ParseDuration(w.Every)
	data, _ := json.Marshal(w)
	row.Output, row.WakeAt = string(data), now.Add(every)
	return false, "", true
}

// Question is an approval or ask step a run waits on, as a person answering
// it sees it: the text, the choices, and who is meant to answer.
type Question struct {
	RunID    string    `json:"run_id"`
	Workflow string    `json:"workflow"`
	Step     string    `json:"step"`
	Type     StepType  `json:"type"`
	Prompt   string    `json:"prompt"`
	Options  []string  `json:"options,omitempty"`
	Approver string    `json:"approver,omitempty"`
	Since    time.Time `json:"since"`
}

// Questions are what a run waiting for a person asks.
func Questions(ctx context.Context, store Store, run Run, rows []RunStep) ([]Question, error) {
	if run.State != RunWaiting {
		return nil, nil
	}
	d, err := store.GetWorkflow(ctx, run.WorkflowID)
	if err != nil {
		return nil, err
	}
	var out []Question
	for _, row := range rows {
		if row.State != StepWaiting || (row.Type != StepApproval && row.Type != StepAsk) {
			continue
		}
		s, _ := d.Step(row.ID)
		out = append(out, Question{RunID: run.ID, Workflow: d.Name, Step: row.ID, Type: row.Type,
			Prompt: row.Prompt, Options: s.Options, Approver: s.Approver, Since: row.StartedAt})
	}
	return out, nil
}

// ApproverOf names who a run's waiting step is meant for, empty for anyone
// who may answer the run's steps.
func ApproverOf(ctx context.Context, store Store, runID, stepID string) (string, error) {
	run, _, err := store.GetRun(ctx, runID)
	if err != nil {
		return "", err
	}
	d, err := store.GetWorkflow(ctx, run.WorkflowID)
	if err != nil {
		return "", err
	}
	s, _ := d.Step(stepID)
	return s.Approver, nil
}

// sweepEvery is how often the runner reads every active run, whatever their
// due times say: a safety net, and how token limits are noticed while a run
// waits on a long execution.
const sweepEvery = time.Minute

// dueBatch is the most runs one pass looks at; the rest wait for the next.
const dueBatch = 500

// dueRuns returns the runs to look at now: those due, or, once a minute,
// every active one.
func (r *Runner) dueRuns(ctx context.Context) ([]Run, error) {
	now := r.now()
	if now.Sub(r.swept) < sweepEvery && !now.Before(r.swept) {
		return r.store.DueRuns(ctx, now, dueBatch)
	}
	r.swept = now
	runs, err := r.store.ActiveRuns(ctx)
	if err != nil {
		return nil, err
	}
	waiting, err := r.store.WaitingRuns(ctx)
	return append(runs, waiting...), err
}

// visit moves a run on as far as it can, then records when to look at it
// next: the earliest wake of its steps or what the visit asked for, or never,
// when it waits only on something that will make it due itself.
func (r *Runner) visit(ctx context.Context, run Run) error {
	r.wakeAt, r.poked = time.Time{}, run.Poked
	err := r.advance(ctx, run.ID)
	// A conflict means someone cancelled or decided in the meantime.
	if err != nil && !errors.Is(err, ErrConflict) {
		// Look again soon, not at once: a run that fails to move would spin.
		r.wakeAt = r.now().Add(5 * time.Second)
	}
	if d, ok := r.cached(run.WorkflowID); ok && d.def.Limits.MaxMinutes > 0 {
		r.noteWake(run.CreatedAt.Add(time.Duration(d.def.Limits.MaxMinutes) * time.Minute))
	}
	if serr := r.store.SetDue(ctx, run.ID, r.poked, r.wakeAt); serr != nil {
		return serr
	}
	if errors.Is(err, ErrConflict) {
		return nil
	}
	return err
}

// compiled is a definition and its program.
type compiled struct {
	def     Definition
	program *Program
}

// maxPrograms bounds the cache of compiled programs.
const maxPrograms = 256

func (r *Runner) cached(workflowID string) (compiled, bool) {
	r.programMu.Lock()
	defer r.programMu.Unlock()
	c, ok := r.programs[workflowID]
	return c, ok
}

// program returns a run's definition and compiled program, read and compiled
// once for each workflow version.
func (r *Runner) program(ctx context.Context, workflowID string) (Definition, *Program, error) {
	if c, ok := r.cached(workflowID); ok {
		return c.def, c.program, nil
	}
	d, err := r.store.GetWorkflow(ctx, workflowID)
	if err != nil {
		return Definition{}, nil, err
	}
	c := compiled{def: d, program: Compile(d)}
	r.programMu.Lock()
	if r.programs == nil || len(r.programs) >= maxPrograms {
		r.programs = map[string]compiled{}
	}
	r.programs[workflowID] = c
	r.programMu.Unlock()
	return c.def, c.program, nil
}

// holdsOutside reports whether a run holds text from outside, which its agent
// steps' prompts may carry: an earlier step's execution read some or a page
// was watched, a run it
// started or the run that started it holds some, or a webhook, a new mail or
// another run's end started it. The last is cautious: the run that ended may have held
// none. seen keeps a run from being looked at twice.
func (r *Runner) holdsOutside(ctx context.Context, run Run, rows []RunStep, seen map[string]bool) (bool, error) {
	seen[run.ID] = true
	if run.TriggerID != "" {
		d, _, err := r.program(ctx, run.WorkflowID)
		if err != nil {
			return false, err
		}
		for _, t := range d.Triggers {
			if t.ID == run.TriggerID && (t.Type == TriggerWebhook || t.Type == TriggerAfter || t.Type == TriggerMail) {
				return true, nil
			}
		}
	}
	others := []string{run.ParentRunID}
	for _, row := range rows {
		// The output of a watch is the page's text.
		if row.Type == StepWaitURL && row.State == StepDone {
			return true, nil
		}
		if row.ExecutionID != "" {
			if held, err := r.starter.Holds(ctx, row.ExecutionID); held || err != nil {
				return held, err
			}
		}
		if row.ChildRunID != "" {
			others = append(others, strings.Split(row.ChildRunID, ",")...)
		}
	}
	for _, id := range others {
		if id == "" || seen[id] {
			continue
		}
		other, otherRows, err := r.store.GetRun(ctx, id)
		if errors.Is(err, ErrNotFound) {
			return true, nil // It was deleted: no one can say what it held.
		}
		if err != nil {
			return false, err
		}
		if held, err := r.holdsOutside(ctx, other, otherRows, seen); held || err != nil {
			return held, err
		}
	}
	return false, nil
}
