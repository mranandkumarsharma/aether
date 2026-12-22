package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"

	"aether/internal/accounts"
	"aether/internal/audit"
	"aether/internal/execution"
	"aether/internal/scheduler"
	"aether/internal/security"
	"aether/internal/storage/sqlite"
	"aether/internal/telegram"
	"aether/internal/tools"
	"aether/internal/workflow"
)

// phone makes the owner's Telegram bridge, or nil when there is no bot token.
// Under the automated tests it talks only to the stand-in at
// AETHER_TELEGRAM_URL, and to nothing without one.
func phone(ctx context.Context, store *sqlite.Store, engine *execution.Engine, sched *scheduler.Scheduler, flows *workflow.Runner,
	runtime *tools.Runtime, trail *audit.Log, log *slog.Logger) *telegram.Bridge {
	base := "https://api.telegram.org"
	if os.Getenv("AETHER_TEST_MODELS") == "1" {
		base = os.Getenv("AETHER_TELEGRAM_URL")
		if base == "" {
			return nil
		}
	}
	token := security.ProviderKey("AETHER_TELEGRAM_TOKEN", "aether-telegram")
	if _, err := token(ctx); err != nil {
		return nil
	}
	record := func(ctx context.Context, action, detail string) {
		if err := trail.Record(ctx, audit.Event{Account: accounts.Owner, Actor: accounts.Owner, Action: action,
			Detail: detail + " (answered in Telegram)"}); err != nil {
			log.Error("could not record an answer given in Telegram", "error", err)
		}
	}
	return &telegram.Bridge{
		Client: &telegram.Client{Base: base, Token: token},
		Store:  store,
		Log:    log.With("part", "telegram"),
		Pending: func(ctx context.Context) ([]telegram.Item, error) {
			return waitingForOwner(ctx, store, runtime)
		},
		Answer: func(ctx context.Context, key string, approve bool) error {
			action := audit.Denied
			if approve {
				action = audit.Approved
			}
			kind, rest, _ := strings.Cut(key, ":")
			switch kind {
			case "approval":
				a, err := engine.Decide(ctx, rest, approve)
				if err != nil {
					return err
				}
				sched.Wake()
				record(ctx, action, a.ToolName+": "+telegram.Line(a.ToolName, a.Arguments))
				return nil
			case "step":
				runID, stepID, _ := strings.Cut(rest, ":")
				if err := workflow.Decide(ctx, store, runID, stepID, approve); err != nil {
					return err
				}
				flows.Wake()
				record(ctx, action, "workflow run "+runID+", step "+stepID)
				return nil
			}
			return errors.New("not something Aether asked")
		},
	}
}

// waitingForOwner is what waits for the owner: agents' calls to approve, and
// workflows' approval steps and questions, each as a short line.
func waitingForOwner(ctx context.Context, store *sqlite.Store, runtime *tools.Runtime) ([]telegram.Item, error) {
	var out []telegram.Item
	xs, err := store.ListExecutions(ctx, execution.StateWaitingForApproval)
	if err != nil {
		return nil, err
	}
	for _, x := range xs {
		approvals, err := store.ListApprovals(ctx, x.ID)
		if err != nil {
			return nil, err
		}
		for _, a := range approvals {
			if a.State == execution.ApprovalPending {
				out = append(out, telegram.Item{Key: "approval:" + a.ID, Line: telegram.Line(a.ToolName, a.Arguments),
					PageOnly: telegram.PageOnly(a.ToolName, runtime.Builtin(a.ToolName))})
			}
		}
	}
	runs, err := store.WaitingRuns(ctx)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		r, rows, err := store.GetRun(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		name := "a workflow"
		if d, err := store.GetWorkflow(ctx, r.WorkflowID); err == nil {
			name = "the workflow " + d.Name
		}
		for _, row := range rows {
			if row.State != workflow.StepWaiting {
				continue
			}
			// The step's own words may hold what earlier steps read: only
			// the workflow and step are named.
			switch row.Type {
			case workflow.StepApproval:
				out = append(out, telegram.Item{Key: "step:" + r.ID + ":" + row.ID,
					Line: capital(name) + " waits for your approval at its step " + row.ID})
			case workflow.StepAsk:
				out = append(out, telegram.Item{Key: "ask:" + r.ID + ":" + row.ID, PageOnly: true,
					Line: capital(name) + " asks you a question at its step " + row.ID})
			}
		}
	}
	return out, nil
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
