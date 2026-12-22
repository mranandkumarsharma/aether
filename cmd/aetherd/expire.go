package main

import (
	"context"
	"log/slog"
	"time"

	"aether/internal/audit"
	"aether/internal/execution"
)

// expireApprovals denies, each minute, the approvals of one account left
// unanswered for longer than after, wakes the scheduler so their runs go on,
// and records each in the audit log. After zero leaves them waiting.
func expireApprovals(ctx context.Context, engine *execution.Engine, wake func(), trail *audit.Log, account string,
	after time.Duration, log *slog.Logger) {
	if after <= 0 {
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		expired, err := engine.ExpireApprovals(ctx, after)
		if err != nil && ctx.Err() == nil {
			log.Warn("could not end approvals left unanswered", "error", err)
		}
		if len(expired) > 0 {
			wake()
		}
		for _, a := range expired {
			if err := trail.Record(ctx, audit.Event{Account: account, Action: audit.Denied,
				Detail: a.ToolName + ": no answer within " + execution.Wait(after)}); err != nil {
				log.Error("could not record an approval that ended", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
