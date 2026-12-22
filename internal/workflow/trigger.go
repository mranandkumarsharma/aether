package workflow

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The kinds of trigger.
const (
	// TriggerTimer starts a run at regular intervals while Aether is running.
	TriggerTimer = "timer"
	// TriggerWebhook starts a run when a program on this Mac sends a request,
	// with the trigger's secret, to the daemon's address. The body is the input.
	TriggerWebhook = "webhook"
	// TriggerFolder starts a run for each file that appears in a folder. The
	// file's full path is the input.
	TriggerFolder = "folder"
	// TriggerAfter starts a run when a run of another workflow ends, with its
	// last answer as the input.
	TriggerAfter = "after"
	// TriggerMail starts a run for each new mail in Mail's inbox, from a
	// sender or with a subject if given, looking every few minutes. The input
	// is the mail's number, sender, subject and time; mail_read gives its text.
	TriggerMail = "mail"
)

const (
	maxTriggers     = 5
	minTimerEvery   = time.Minute
	maxTimerEvery   = 7 * 24 * time.Hour
	maxTriggerInput = 4 << 10
	// defaultTimerInput is what a timer's run is given when none is written.
	defaultTimerInput = "scheduled run"
	// defaultHookInput is what a webhook's run is given when the request has no body.
	defaultHookInput = "webhook call"
	maxFolderPath    = 1024
	maxFolderPattern = 100
	maxMailWords     = 200
)

// Trigger says when a workflow starts by itself. Starting one by hand, from the
// page, the command line, or the API, needs no trigger.
type Trigger struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	// Every is how often a timer fires, such as 1h. Runs missed while Aether
	// was off are not made up, and a timer waits while its last run is still
	// going.
	Every string `json:"every,omitempty"`
	// Cron, instead of Every, names the times a timer fires, such as
	// "0 9 * * MON-FRI", by the clock of Zone: a name such as Europe/London, or
	// the Mac's own zone if empty.
	Cron string `json:"cron,omitempty"`
	Zone string `json:"zone,omitempty"`
	// Missed is what a timer does about a time that passed while Aether was
	// not running: "" runs once when it can (however many times were missed),
	// "skip" waits for the next time.
	Missed string `json:"missed,omitempty"`
	// Folder is the folder a folder trigger watches, a full path, and Pattern
	// the names it cares about, such as *.pdf; every name if empty.
	Folder  string `json:"folder,omitempty"`
	Pattern string `json:"pattern,omitempty"`
	// Workflow is the workflow an after trigger follows, and On when: done
	// (it completed, the default), failed, or ended (either).
	Workflow string `json:"workflow,omitempty"`
	On       string `json:"on,omitempty"`
	// From and Subject narrow a mail trigger to mail whose sender, or
	// subject, contains them. Every is how often it looks: 5m if empty.
	From    string `json:"from,omitempty"`
	Subject string `json:"subject,omitempty"`
	// Input is the text each run of a timer is given, or a webhook's run when
	// the request has no body.
	Input string `json:"input,omitempty"`
	// Enabled switches the trigger on. Saving a trigger that is off starts
	// nothing.
	Enabled bool `json:"enabled,omitempty"`
}

// Next is when a timer that is going from the given time fires next. A trigger
// that passed the check always has one.
func (t Trigger) Next(from time.Time) time.Time {
	if t.Cron == "" {
		d, _ := time.ParseDuration(t.Every)
		return from.Add(d)
	}
	s, err := ParseCron(t.Cron)
	if err != nil {
		return from.Add(maxTimerEvery)
	}
	at, ok := s.Next(from, t.location())
	if !ok {
		return from.Add(maxTimerEvery)
	}
	return at
}

// Spec names the schedule, so that a change to it can be seen.
func (t Trigger) Spec() string {
	switch t.Type {
	case TriggerWebhook:
		return "webhook"
	case TriggerFolder:
		return "folder " + t.Folder + " " + t.Pattern
	case TriggerMail:
		return "mail from " + strconv.Quote(t.From) + " subject " + strconv.Quote(t.Subject) + " every " + t.mailEvery().String()
	}
	if t.Cron == "" {
		return "every " + t.Every
	}
	return "cron " + t.Cron + " in " + t.Zone
}

func (t Trigger) location() *time.Location {
	if t.Zone == "" {
		return time.Local
	}
	loc, err := time.LoadLocation(t.Zone)
	if err != nil {
		return time.Local
	}
	return loc
}

// RunInput is the input of a run this trigger starts.
func (t Trigger) RunInput() string {
	if t.Input == "" && t.Type == TriggerWebhook {
		return defaultHookInput
	}
	if t.Input == "" {
		return defaultTimerInput
	}
	return t.Input
}

func checkTriggers(triggers []Trigger) error {
	if len(triggers) > maxTriggers {
		return fmt.Errorf("a workflow has at most %d triggers", maxTriggers)
	}
	seen := map[string]bool{}
	for _, t := range triggers {
		if !name.MatchString(t.ID) || seen[t.ID] {
			return fmt.Errorf("trigger id %q is invalid or repeated", t.ID)
		}
		seen[t.ID] = true
		var err error
		switch t.Type {
		case TriggerTimer:
			if t.Folder != "" || t.Pattern != "" {
				err = fmt.Errorf("folder and pattern go with a folder trigger")
			} else if t.Missed != "" && t.Missed != "skip" {
				err = fmt.Errorf(`missed is empty (run once when Aether can) or "skip"`)
			} else {
				err = checkSchedule(t)
			}
		case TriggerWebhook:
			if t.Every != "" || t.Cron != "" || t.Zone != "" || t.Folder != "" || t.Pattern != "" {
				err = fmt.Errorf("a webhook takes only an input")
			}
		case TriggerFolder:
			err = checkFolder(t)
		case TriggerMail:
			err = checkMail(t)
		case TriggerAfter:
			switch {
			case !name.MatchString(t.Workflow):
				err = fmt.Errorf("an after trigger needs the name of the workflow it follows")
			case !slices.Contains([]string{"", "done", "failed", "ended"}, t.On):
				err = fmt.Errorf("on must be done, failed, or ended")
			case t.Every != "" || t.Cron != "" || t.Zone != "" || t.Folder != "" || t.Pattern != "" || t.Input != "":
				err = fmt.Errorf("an after trigger takes a workflow and on; its input is that run's last answer")
			}
		default:
			err = fmt.Errorf("type must be %s, %s, %s, %s, or %s", TriggerTimer, TriggerWebhook, TriggerFolder, TriggerAfter, TriggerMail)
		}
		if t.Type != TriggerTimer && t.Missed != "" {
			err = fmt.Errorf("missed goes with a timer")
		}
		if t.Type != TriggerAfter && (t.Workflow != "" || t.On != "") {
			err = fmt.Errorf("workflow and on go with an after trigger")
		}
		if t.Type != TriggerMail && (t.From != "" || t.Subject != "") {
			err = fmt.Errorf("from and subject go with a mail trigger")
		}
		if err != nil {
			return fmt.Errorf("trigger %q: %w", t.ID, err)
		}
		if len(t.Input) > maxTriggerInput {
			return fmt.Errorf("trigger %q: the input is longer than %d KiB", t.ID, maxTriggerInput>>10)
		}
	}
	return nil
}

// checkSchedule checks that a timer has one way of saying when: every, or cron.
// checkMail checks a mail trigger.
func checkMail(t Trigger) error {
	switch {
	case t.Cron != "" || t.Zone != "" || t.Folder != "" || t.Pattern != "" || t.Input != "":
		return fmt.Errorf("a mail trigger takes from, subject and every; each run's input is the mail's sender and subject")
	case len(t.From) > maxMailWords || len(t.Subject) > maxMailWords:
		return fmt.Errorf("from and subject are at most %d characters", maxMailWords)
	case strings.ContainsFunc(t.From+t.Subject, func(r rune) bool { return r < 32 }) || !utf8.ValidString(t.From+t.Subject):
		return fmt.Errorf("from and subject are one line of text")
	}
	if t.Every != "" {
		d, err := time.ParseDuration(t.Every)
		if err != nil || d < time.Minute || d > time.Hour {
			return fmt.Errorf("every is how often to look, from 1m to 1h")
		}
	}
	return nil
}

// mailEvery is how often a mail trigger looks.
func (t Trigger) mailEvery() time.Duration {
	if d, err := time.ParseDuration(t.Every); err == nil && t.Every != "" {
		return d
	}
	return 5 * time.Minute
}

// checkFolder checks a folder trigger. The folder need not exist yet: it may be
// on a disk that is not plugged in.
func checkFolder(t Trigger) error {
	switch {
	case t.Every != "" || t.Cron != "" || t.Zone != "" || t.Input != "":
		return fmt.Errorf("a folder trigger takes a folder and a pattern; each run's input is the file's path")
	case !filepath.IsAbs(t.Folder) || filepath.Clean(t.Folder) != t.Folder:
		return fmt.Errorf("folder must be a full path, such as /Users/you/Downloads")
	case len(t.Folder) > maxFolderPath || !utf8.ValidString(t.Folder):
		return fmt.Errorf("folder is too long")
	case len(t.Pattern) > maxFolderPattern:
		return fmt.Errorf("pattern is too long")
	}
	if _, err := filepath.Match(t.Pattern, ""); err != nil {
		return fmt.Errorf("pattern %q is not a pattern such as *.pdf", t.Pattern)
	}
	return nil
}

func checkSchedule(t Trigger) error {
	if (t.Every == "") == (t.Cron == "") {
		return fmt.Errorf("give either every, such as 6h, or cron, such as 0 9 * * MON-FRI")
	}
	if t.Cron == "" {
		if t.Zone != "" {
			return fmt.Errorf("zone goes with cron, not every")
		}
		if d, err := time.ParseDuration(t.Every); err != nil || d < minTimerEvery || d > maxTimerEvery {
			return fmt.Errorf("every must be from %s to %s, such as 6h", minTimerEvery, maxTimerEvery)
		}
		return nil
	}
	if len(t.Cron) > 100 || len(t.Zone) > 64 {
		return fmt.Errorf("cron or zone is too long")
	}
	s, err := ParseCron(t.Cron)
	if err != nil {
		return err
	}
	if t.Zone != "" {
		if _, err := time.LoadLocation(t.Zone); err != nil {
			return fmt.Errorf("zone %q is not a time zone name such as Europe/London", t.Zone)
		}
	}
	if _, ok := s.Next(time.Now(), t.location()); !ok {
		return fmt.Errorf("cron %q names no time in the next %d years", t.Cron, searchYears)
	}
	return nil
}

// What a trigger did when it came due, was called, or saw a file.
const (
	// TimerStarted means it started a run.
	TimerStarted = "STARTED"
	// TimerSkipped means its last run was still going, so it started none.
	TimerSkipped = "SKIPPED"
	// TimerFailed means it could not start a run.
	TimerFailed = "FAILED"
	// TimerRefused means a webhook call was turned away, such as for a wrong secret.
	TimerRefused = "REFUSED"
	// TimerWatching means a folder trigger began watching, or could not look.
	TimerWatching = "WATCHING"
)

// maxTimerLog is how many events are kept for each timer.
const maxTimerLog = 50

// TimerEvent is one time a timer came due.
type TimerEvent struct {
	At      time.Time
	Outcome string
	RunID   string
	Detail  string
}

// Timer is when a timer fires next, and the run it last started.
type Timer struct {
	Key     string
	Next    time.Time
	LastRun string
	// Spec is the schedule Next was worked out from; empty for a timer made
	// before schedules were recorded.
	Spec string
}

// TimerKey names a timer by its workflow and trigger, so that it carries over to
// a new version of the workflow.
func TimerKey(workflowName, triggerID string) string { return workflowName + "/" + triggerID }

// follows says whether an after trigger starts a run when the run it follows
// ends in state.
func (t Trigger) follows(state RunState) bool {
	switch t.On {
	case "failed":
		return state == RunFailed
	case "ended":
		return state == RunCompleted || state == RunFailed
	}
	return state == RunCompleted
}
