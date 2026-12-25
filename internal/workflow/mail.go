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

// Inbox is mail found. Box names the inbox the mails' numbers belong to: in
// another, such as after signing in to another address, they mean other mail.
type Inbox struct {
	Box   string
	Mails []Mail
}

// boxMark is how the box is kept among the mail seen.
func boxMark(box string) string { return "box " + box }

// maxMailStarts is the most runs a mail trigger starts each time it looks;
// more new mail waits for the next look.
const maxMailStarts = 5

// maxMailSeen is how many mails a mail trigger remembers having seen, the
// latest: far more than it is ever given at once.
const maxMailSeen = 500

// mailWait is how long a pass waits for a look at the inbox it has just begun.
// A server that takes longer is heard at a later pass, and holds up no run.
const mailWait = 200 * time.Millisecond

// mailTime is the longest a look at the inbox may take.
const mailTime = time.Minute

// mailLook is a look at the inbox under way: what it found is there once done
// is closed.
type mailLook struct {
	spec  string
	done  chan struct{}
	inbox Inbox
	err   error
}

// lookAtMail begins a look at the inbox in the background, or takes one that
// has ended; it returns nil while it is under way.
func (r *Runner) lookAtMail(ctx context.Context, key string, t Trigger) *mailLook {
	l, found := r.mail[key]
	if !found || l.spec != t.Spec() {
		l = &mailLook{spec: t.Spec(), done: make(chan struct{})}
		if r.mail == nil {
			r.mail = map[string]*mailLook{}
		}
		r.mail[key] = l
		go func() {
			defer close(l.done)
			ctx, cancel := context.WithTimeout(ctx, mailTime)
			defer cancel()
			l.inbox, l.err = r.Mail(ctx, t.From, t.Subject)
		}()
		select {
		case <-l.done:
		case <-time.After(mailWait):
		}
	}
	select {
	case <-l.done:
		delete(r.mail, key)
		return l
	default:
		return nil
	}
}

// watchMail starts a run for each mail that has come into the inbox since a
// mail trigger last looked. The mail there when it is switched on, or when its
// sender, subject or inbox changes, is left alone. What it has seen is kept in the
// database, so a restart neither misses mail nor starts a run twice.
func (r *Runner) watchMail(ctx context.Context, d Definition, t Trigger, now time.Time) error {
	key := TimerKey(d.Name, t.ID)
	timer, found, err := r.store.Timer(ctx, key)
	if err != nil {
		return err
	}
	if !t.Enabled {
		delete(r.mailAgain, key+" "+t.Spec())
		if found && timer.Spec != triggerOff {
			return r.store.RescheduleTimer(ctx, key, triggerOff, timer.Next)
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
	// The same after a look that failed: a server asked again and again with a
	// password it refuses locks the account.
	if now.Before(r.mailAgain[key+" "+t.Spec()]) {
		return nil
	}
	look := r.lookAtMail(ctx, key, t)
	if look == nil {
		return nil
	}
	next := now.Add(t.mailEvery())
	if look.err != nil {
		if r.mailAgain == nil {
			r.mailAgain = map[string]time.Time{}
		}
		r.mailAgain[key+" "+t.Spec()] = next
		r.troubled(ctx, key, now, "could not look at the mail: "+look.err.Error())
		return nil
	}
	mails, mark := look.inbox.Mails, boxMark(look.inbox.Box)
	delete(r.trouble, key)
	seen, err := r.store.FolderSeen(ctx, key)
	if err != nil {
		return err
	}
	if !found || timer.Spec != t.Spec() || !slices.Contains(seen, mark) {
		ids := []string{mark}
		for _, m := range mails {
			ids = append(ids, m.ID)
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

	// Mail out of view is still remembered: it comes back once newer mail is
	// deleted, and is not new then.
	seen = slices.DeleteFunc(seen, func(id string) bool { return id == mark })
	// Mail comes newest first; the oldest new mail starts first.
	started := 0
	for i := len(mails) - 1; i >= 0 && started < maxMailStarts; i-- {
		m := mails[i]
		if slices.Contains(seen, m.ID) {
			continue
		}
		started++
		// The start is recorded before the run is made: a crash may lose a
		// run, never start one twice.
		seen = append(seen, m.ID)
		seen = seen[max(0, len(seen)-maxMailSeen):]
		if err := r.store.SetFolderSeen(ctx, key, append([]string{mark}, seen...)); err != nil {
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
	return nil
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
