// Package scheduler runs queued executions with bounded concurrency. The
// database is the queue; nothing held here needs to survive a restart.
package scheduler

import (
	"context"
	"log/slog"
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
}

type Scheduler struct {
	engine Engine
	queue  Queue
	max    int
	log    *slog.Logger
	wake   chan struct{}

	mu      sync.Mutex
	running map[string]context.CancelFunc
	wg      sync.WaitGroup
}

func New(engine Engine, queue Queue, maxConcurrent int, log *slog.Logger) *Scheduler {
	return &Scheduler{
		engine:  engine,
		queue:   queue,
		max:     max(maxConcurrent, 1),
		log:     log,
		wake:    make(chan struct{}, 1),
		running: make(map[string]context.CancelFunc),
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

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range queued {
		if len(s.running) >= s.max || ctx.Err() != nil {
			return
		}
		if _, ok := s.running[x.ID]; ok {
			continue
		}
		runCtx, cancel := context.WithCancel(ctx)
		s.running[x.ID] = cancel
		s.wg.Add(1)
		go s.run(runCtx, cancel, x.ID)
	}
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
	if cancel, ok := s.running[executionID]; ok {
		cancel()
	}
	return x, nil
}
