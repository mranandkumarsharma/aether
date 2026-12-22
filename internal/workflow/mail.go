package workflow

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Mail is one message in the inbox, as a mail trigger sees it.
type Mail struct {
	ID, Received, From, Subject string
}

// maxMailStarts is the most runs a mail trigger starts each time it looks;
// more new mail waits for the next look.
const maxMailStarts = 5

// watchMail starts a run for each mail that has come into the inbox since a
// mail trigger last looked. The mail there when it is switched on, or when its
// sender or subject changes, is left alone. What it has seen is kept in the
// database, so a restart neither misses mail nor starts a run twice.
func (r *Runner) watchMail(ctx context.Context, d Definition, t Trigger, now time.Time) error {
	key := TimerKey(d.Name, t.ID)
	timer, found, err := r.store.Timer(ctx, key)
	if err != nil {
		return err
	}
	if !t.Enabled {
		if found && timer.Spec != folderOff {
			return r.store.RescheduleTimer(ctx, key, folderOff, timer.Next)
		}
		return nil
	}
	// It looks every few minutes, not at every check: each look asks Mail.
	if found && timer.Spec == t.Spec() && now.Before(timer.Next) {
		return nil
	}
	if r.Mail == nil {
		r.troubled(ctx, key, now, "not watching: mail can be read only by an admin's account on this Mac")
		return nil
	}
	mails, err := r.Mail(ctx, t.From, t.Subject)
	if err != nil {
		r.troubled(ctx, key, now, "could not look at the mail: "+err.Error())
		return nil
	}
	delete(r.trouble, key)
	next := now.Add(t.mailEvery())
	if !found || timer.Spec != t.Spec() {
		ids := make([]string, len(mails))
		for i, m := range mails {
			ids[i] = m.ID
		}
		if err := r.store.SetFolderSeen(ctx, key, ids); err != nil {
			return err
		}
		if !found {
			err = r.store.StartTimer(ctx, key, t.Spec(), next)
		} else {
			err = r.store.RescheduleTimer(ctx, key, t.Spec(), next)
		}
		if err != nil {
			return err
		}
		r.note(ctx, key, TimerEvent{At: now, Outcome: TimerWatching, Detail: "began watching the inbox, leaving alone " + mailCount(len(mails))})
		return nil
	}
	if err := r.store.RescheduleTimer(ctx, key, t.Spec(), next); err != nil {
		return err
	}

	seen, err := r.store.FolderSeen(ctx, key)
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(seen))
	for _, id := range seen {
		known[id] = true
	}
	// Mail comes newest first; the oldest new mail starts first. Mail no
	// longer in what Mail gives is forgotten.
	var keep []string
	// claimed is what has been seen, and grows as runs start: a crash part
	// way through forgets nothing.
	claimed := slices.Clone(seen)
	started := 0
	for i := len(mails) - 1; i >= 0; i-- {
		m := mails[i]
		if known[m.ID] {
			keep = append(keep, m.ID)
			continue
		}
		if started == maxMailStarts {
			continue
		}
		started++
		// The start is recorded before the run is made: a crash may lose a
		// run, never start one twice.
		keep = append(keep, m.ID)
		claimed = append(claimed, m.ID)
		if err := r.store.SetFolderSeen(ctx, key, claimed); err != nil {
			return err
		}
		input := "New mail #" + m.ID + " from " + m.From + ": " + m.Subject + " (" + m.Received + ")"
		run, err := StartRun(ctx, r.store, d, truncate(input, maxTriggerInput))
		if err == nil {
			run.TriggerID = t.ID
			err = r.store.CreateRun(ctx, run)
		}
		if err != nil {
			r.note(ctx, key, TimerEvent{At: now, Outcome: TimerFailed, Detail: truncate("#"+m.ID+": "+err.Error(), 300)})
			continue
		}
		r.log.Info("a new mail started a run", "workflow", d.Name, "mail", m.ID, "run", run.ID)
		r.note(ctx, key, TimerEvent{At: now, Outcome: TimerStarted, RunID: run.ID, Detail: truncate("#"+m.ID+" "+m.Subject, 300)})
		if err := r.store.NoteTimerRun(ctx, key, run.ID); err != nil {
			return err
		}
	}
	slices.Sort(keep)
	slices.Sort(seen)
	if slices.Equal(keep, seen) {
		return nil
	}
	return r.store.SetFolderSeen(ctx, key, keep)
}

func mailCount(n int) string {
	switch n {
	case 0:
		return "nothing, as no matching mail was there"
	case 1:
		return "the 1 matching mail already there"
	}
	return fmt.Sprintf("the %d matching mails already there", n)
}
