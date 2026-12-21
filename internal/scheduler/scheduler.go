// Package scheduler runs queued executions with bounded concurrency. The
// database is the queue; nothing held here needs to survive a restart.
//
// A person waiting comes first: chat turns and runs started by hand go before
// workflow steps, and, with more than one slot, workflow steps never take the
// last one, so a chat is never stuck behind a busy workflow.
package scheduler

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"aether/internal/execution"
)

// Engine is the part of the execution engine the scheduler drives.
type Engine interface {
	Run(ctx context.Context, executionID string) error
	Cancel(ctx context.Context, executionID string) (execution.Execution, error)
}

type Queue interface {
	ListExecutions(ctx context.Context, states ...execution.State) ([]execution.Execution, error)
	// ExecutionSources says which executions are parts of something; those
	// that are steps of a workflow run wait behind the others.
	ExecutionSources(ctx context.Context, ids []string) (map[string]execution.Source, error)
}

// slot is one execution at work.
type slot struct {
	cancel context.CancelFunc
	// background is a workflow's step, which no one is watching for.
	background bool
}

type Scheduler struct {
	engine Engine
	queue  Queue
	max    int
	log    *slog.Logger
	wake   chan struct{}

	mu      sync.Mutex
	running map[string]slot
	wg      sync.WaitGroup

	// Finished, when set, is told each time an execution stops running, so
	// that a workflow waiting on it goes on at once. Set it before Run.
	Finished func()
}

func New(engine Engine, queue Queue, maxConcurrent int, log *slog.Logger) *Scheduler {
	return &Scheduler{
		engine:  engine,
		queue:   queue,
		max:     max(maxConcurrent, 1),
		log:     log,
		wake:    make(chan struct{}, 1),
		running: make(map[string]slot),
	}
}

// Wake asks the scheduler to look for queued work now.
func (s *Scheduler) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run dispatches work until ctx ends, then waits for running work to stop.
func (s *Scheduler) Run(ctx context.Context) {
	// The ticker retries dispatch after a failed queue read.
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	defer s.wg.Wait()
	for {
		s.dispatch(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-ticker.C:
		}
	}
}

func (s *Scheduler) dispatch(ctx context.Context) {
	queued, err := s.queue.ListExecutions(ctx, execution.StateQueued)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("list queued executions", "error", err)
		}
		return
	}

	ids := make([]string, len(queued))
	for i, x := range queued {
		ids[i] = x.ID
	}
	sources, err := s.queue.ExecutionSources(ctx, ids)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("read what queued executions belong to", "error", err)
		}
		return
	}
	background := func(id string) bool { return sources[id].Kind == execution.SourceWorkflow }
	// People first; each kind keeps the queue's own order.
	slices.SortStableFunc(queued, func(a, b execution.Execution) int {
		return cmp.Compare(boolInt(background(a.ID)), boolInt(background(b.ID)))
	})

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range queued {
		if len(s.running) >= s.max || ctx.Err() != nil {
			return
		}
		if _, ok := s.running[x.ID]; ok {
			continue
		}
		bg := background(x.ID)
		// The last slot is kept for a person, when there is more than one.
		if bg && s.max > 1 && s.busyInBackground() >= s.max-1 {
			continue
		}
		runCtx, cancel := context.WithCancel(ctx)
		s.running[x.ID] = slot{cancel: cancel, background: bg}
		s.wg.Add(1)
		go s.run(runCtx, cancel, x.ID)
	}
}

// busyInBackground counts the workflow steps at work. Call with mu held.
func (s *Scheduler) busyInBackground() int {
	n := 0
	for _, sl := range s.running {
		if sl.background {
			n++
		}
	}
	return n
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Scheduler) run(ctx context.Context, cancel context.CancelFunc, executionID string) {
	defer s.wg.Done()
	err := s.engine.Run(ctx, executionID)
	if err != nil {
		s.log.Error("execution stopped", "execution_id", executionID, "error", err)
	}
	cancel()

	s.mu.Lock()
	delete(s.running, executionID)
	s.mu.Unlock()
	if s.Finished != nil {
		s.Finished()
	}
	// Waking after an error could spin on an execution that cannot start.
	if err == nil {
		s.Wake()
	}
}

// Cancel persists the cancellation first, then interrupts any running work.
func (s *Scheduler) Cancel(ctx context.Context, executionID string) (execution.Execution, error) {
	x, err := s.engine.Cancel(ctx, executionID)
	if err != nil {
		return x, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sl, ok := s.running[executionID]; ok {
		sl.cancel()
	}
	return x, nil
}
