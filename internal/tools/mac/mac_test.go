package mac

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

// fake records what would have been run, and answers with reply.
type fake struct {
	program string
	args    []string
	reply   string
}

func (f *fake) run(_ context.Context, program string, args ...string) (string, error) {
	f.program, f.args = program, args
	return f.reply, nil
}

// given is what follows "--": the values the script was given.
func (f *fake) given() []string {
	i := slices.Index(f.args, "--")
	return f.args[i+1:]
}

func tool(t *testing.T, f *fake, name string) toolkit.Tool {
	t.Helper()
	for _, tl := range Tools(f.run) {
		if tl.Name == name {
			return tl
		}
	}
	t.Fatalf("no tool %s", name)
	return toolkit.Tool{}
}

func call(t *testing.T, f *fake, name string, args toolkit.Args) (string, error) {
	t.Helper()
	return tool(t, f, name).Run(context.Background(), agent.Agent{}, args, execution.Call{})
}

func TestEveryToolIsNamedAndChangesAsk(t *testing.T) {
	var names []string
	// An event to find, for the tools that look one up before asking.
	for _, tl := range Tools((&fake{reply: anEvent}).run) {
		names = append(names, tl.Name)
		changes := !tl.ReadOnly
		if changes != (tl.Preview != nil) {
			t.Errorf("%s: a tool that changes something must show what it will do", tl.Name)
		}
		// An approval holds a precondition; the runtime refuses a call without.
		if tl.Preview != nil {
			if _, pre, _ := tl.Preview(agent.Agent{}, toolkit.Args{"title": "x", "url": "https://a.b", "id": "E1"}); pre == "" {
				t.Errorf("%s: no precondition", tl.Name)
			}
		}
	}
	if !slices.Equal(names, Names) {
		t.Errorf("tools %v, Names %v", names, Names)
	}
	for _, read := range []string{"reminders_list", "calendar_list", "calendar_free", "clipboard_copy", "speak"} {
		if !tool(t, &fake{}, read).ReadOnly {
			t.Errorf("%s asks", read)
		}
	}
}

func TestAReminderGetsItsWordsOnlyAsArguments(t *testing.T) {
	f := &fake{}
	// Words that would break out of a script, were they pasted in.
	title := `milk" & (do shell script "rm -rf ~") & "`
	if _, err := call(t, f, "reminders_add", toolkit.Args{"title": title, "due": "2026-12-22 09:30", "list": "Groceries"}); err != nil {
		t.Fatal(err)
	}
	if f.program != "/usr/bin/osascript" || !slices.Equal(f.given(), []string{title, "", "Groceries", "1", "2026", "12", "22", "9", "30"}) {
		t.Errorf("ran %s %q", f.program, f.given())
	}
	for _, a := range f.args[:slices.Index(f.args, "--")] {
		if strings.Contains(a, "milk") {
			t.Errorf("the title reached the script: %q", a)
		}
	}
	if _, err := call(t, f, "reminders_add", toolkit.Args{"title": "x", "due": "next blue moon"}); err == nil {
		t.Error("took a date it cannot read")
	}
	if _, err := call(t, f, "reminders_add", toolkit.Args{"title": "  "}); err == nil {
		t.Error("took an empty title")
	}
}

func TestDatesAreReadInThisMacsZone(t *testing.T) {
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.Local)
	for in, want := range map[string]string{
		"2026-12-22 09:30":  "2026-12-22 09:30",
		"2026-12-22":        "2026-12-22 09:00",
		"tomorrow 7:15":     "2026-12-22 07:15",
		"Today at 17:30":    "2026-12-21 17:30",
		"tomorrow":          "2026-12-22 09:00",
		"2026-12-24T18:00":  "2026-12-24 18:00",
		"2026-12-22 3:04pm": "2026-12-22 15:04",
	} {
		got, ok, err := when(in, now)
		if err != nil || !ok || got.Format("2006-01-02 15:04") != want {
			t.Errorf("%q: %v %v %v", in, got, ok, err)
		}
	}
	if _, ok, err := when("", now); ok || err != nil {
		t.Error("empty is no date")
	}
}

func TestEventsNotesMailAndTheRest(t *testing.T) {
	f := &fake{}
	if _, err := call(t, f, "calendar_add", toolkit.Args{"title": "Dentist", "start": "2026-12-22 14:00"}); err != nil {
		t.Fatal(err)
	}
	// An hour long unless an end is given.
	if g := f.given(); !slices.Equal(g[3:], []string{"2026", "12", "22", "14", "0", "2026", "12", "22", "15", "0"}) {
		t.Errorf("event parts %q", g)
	}
	if _, err := call(t, f, "calendar_add", toolkit.Args{"title": "x", "start": "2026-12-22 14:00", "end": "2026-12-22 13:00"}); err == nil {
		t.Error("took an end before the start")
	}

	f.reply = "2026-12-22 10:00–11:00  B (Work)\n2026-12-22 08:00–09:00  A (Home)"
	out, err := call(t, f, "calendar_list", toolkit.Args{"days": float64(2)})
	if err != nil || !strings.HasPrefix(out, "2026-12-22 08:00") || f.given()[0] != "2" {
		t.Errorf("calendar = %q, %v, %q", out, err, f.given())
	}
	f.reply = ""
	if out, _ := call(t, f, "calendar_list", toolkit.Args{}); out != "Nothing on the calendar." {
		t.Errorf("empty calendar = %q", out)
	}

	if _, err := call(t, f, "notes_add", toolkit.Args{"title": "Plan <b>", "body": "one\ntwo & three"}); err != nil {
		t.Fatal(err)
	}
	if page := f.given()[0]; page != "<div><h1>Plan &lt;b&gt;</h1></div><div>one<br>two &amp; three</div>" {
		t.Errorf("note = %q", page)
	}

	if _, err := call(t, f, "mail_draft", toolkit.Args{"to": "ana@example.com, bo@example.com", "subject": "Hi", "body": "Hello"}); err != nil {
		t.Fatal(err)
	}
	if g := f.given(); g[2] != "ana@example.com\nbo@example.com" {
		t.Errorf("addresses %q", g)
	}
	if _, err := call(t, f, "mail_draft", toolkit.Args{"to": "not an address", "subject": "x", "body": "x"}); err == nil {
		t.Error("took a bad address")
	}

	if _, err := call(t, f, "open_link", toolkit.Args{"url": "https://example.com/a?b=1"}); err != nil || f.program != "/usr/bin/open" ||
		!slices.Equal(f.args, []string{"--", "https://example.com/a?b=1"}) {
		t.Errorf("open %s %q %v", f.program, f.args, err)
	}
	for _, bad := range []toolkit.Args{{"url": "file:///etc/passwd"}, {"url": "javascript:alert(1)"}, {"app": "../evil"}, {}} {
		if _, err := call(t, f, "open_link", bad); err == nil {
			t.Errorf("opened %v", bad)
		}
	}
	if _, err := call(t, f, "speak", toolkit.Args{"text": "-v Bad hello"}); err != nil || !slices.Equal(f.args, []string{"--", "-v Bad hello"}) {
		t.Errorf("say %q %v", f.args, err)
	}
	if _, err := call(t, f, "clipboard_copy", toolkit.Args{"text": "copied"}); err != nil || f.given()[0] != "copied" {
		t.Errorf("clipboard %q %v", f.args, err)
	}
	if s, _, err := tool(t, f, "reminders_add").Preview(agent.Agent{}, toolkit.Args{"title": "Milk", "due": "tomorrow 9:00"}); err != nil || s != "Add a reminder: Milk, due "+time.Now().AddDate(0, 0, 1).Format("Mon 2 Jan 2006")+" 09:00" {
		t.Errorf("preview = %q %v", s, err)
	}
}

func TestASentMailIsExactlyWhatWasApproved(t *testing.T) {
	args := toolkit.Args{"to": "ana@x.org, bo@x.org", "cc": "cy@x.org", "subject": "Lunch", "body": "Friday?\n\"& quit\"\n— A"}
	f := &fake{reply: "ok"}
	tl := tool(t, f, "mail_send")
	summary, pre, err := tl.Preview(agent.Agent{}, args)
	if err != nil || pre == "" {
		t.Fatal(pre, err)
	}
	want := "Send an email. Once sent it cannot be taken back.\nTo: ana@x.org, bo@x.org\nCc: cy@x.org\nSubject: Lunch\n\nFriday?\n\"& quit\"\n— A"
	if summary != want {
		t.Errorf("summary\n%s\nwant\n%s", summary, want)
	}
	if f.program != "" {
		t.Fatal("showing what will be sent ran something")
	}
	out, err := call(t, f, "mail_send", args)
	if err != nil || out != `Sent "Lunch" to ana@x.org, bo@x.org, cy@x.org.` {
		t.Fatalf("%q %v", out, err)
	}
	if got := f.given(); !slices.Equal(got, []string{"Lunch", "Friday?\n\"& quit\"\n— A", "ana@x.org\nbo@x.org", "cy@x.org"}) {
		t.Errorf("given %q", got)
	}
	for _, a := range f.args[:slices.Index(f.args, "--")] {
		if strings.Contains(a, "quit") || strings.Contains(a, "ana@") {
			t.Errorf("the message is in the script: %s", a)
		}
	}
	// Mail did not take it.
	if _, err := call(t, &fake{reply: "not sent"}, "mail_send", args); err == nil {
		t.Error("no error when Mail did not send")
	}
	for _, bad := range []toolkit.Args{
		{"to": "", "subject": "s", "body": "b"},
		{"to": "ana", "subject": "s", "body": "b"},
		{"to": "a@x.org", "cc": "Bo <bo@x.org>", "subject": "s", "body": "b"},
		{"to": "a@x.org", "subject": "", "body": "b"},
		{"to": "a@x.org", "subject": "s", "body": strings.Repeat("b", maxText+1)},
		{"to": "a@x.org\rb@evil.example", "subject": "s", "body": "b"},
		{"to": "a@x.org\u2029b@evil.example", "subject": "s", "body": "b"},
		{"to": strings.Repeat("a@x.org,", 15), "cc": strings.Repeat("c@x.org,", 6), "subject": "s", "body": "b"},
	} {
		if _, _, err := tl.Preview(agent.Agent{}, bad); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}

const anEvent = "Work\x1fStand-up\x1f2026-12-22 09:00\x1f2026-12-22 09:30\x1f0\x1f0"

// TestScriptsCompile checks every script with osacompile, which reads the
// apps' dictionaries without running anything. Set AETHER_MAC_APPS=1.
func TestScriptsCompile(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("AETHER_MAC_APPS") == "" {
		t.Skip("set AETHER_MAC_APPS=1 on a Mac to compile the scripts")
	}
	for name, lines := range map[string][]string{"addReminder": addReminder, "listReminders": listReminders,
		"addEvent": addEvent, "listEvents": listEvents, "addNote": addNote, "draftMail": draftMail,
		"sendMail":  sendMail,
		"findEvent": findEvent, "updateEvent": updateEvent, "deleteEvent": deleteEvent, "dayEvents": dayEvents} {
		args := []string{"-o", filepath.Join(t.TempDir(), name+".scpt")}
		for _, l := range lines {
			args = append(args, "-e", l)
		}
		if out, err := exec.Command("/usr/bin/osacompile", args...).CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
}

// An app that does not answer in time is reported as busy, in plain words.
func TestAnAppThatDoesNotAnswerIsCalledBusy(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("System runs only on macOS")
	}
	_, err := System(context.Background(), "/bin/sh", "-c",
		"echo '554:580: execution error: Mail got an error: AppleEvent timed out. (-1712)' >&2; exit 1")
	if err == nil || !strings.Contains(err.Error(), "did not answer in time") || !strings.Contains(err.Error(), "downloading") {
		t.Fatalf("%v", err)
	}
}

// What is approved says everything the call will do, and the day itself: a
// "tomorrow" approved before midnight does not become the day after.
func TestAnApprovalNamesTheDayAndHoldsForIt(t *testing.T) {
	at := time.Date(2026, 12, 26, 23, 50, 0, 0, time.Local)
	f := &fake{reply: "ok"}
	find := func(name string) toolkit.Tool {
		for _, tl := range tools(f.run, func() time.Time { return at }) {
			if tl.Name == name {
				return tl
			}
		}
		t.Fatal(name)
		return toolkit.Tool{}
	}
	for name, c := range map[string]struct {
		args toolkit.Args
		want string
	}{
		"reminders_add": {toolkit.Args{"title": "Milk", "due": "tomorrow 9:00", "notes": "oat"},
			"Add a reminder: Milk, due Sun 27 Dec 2026 09:00\nnotes: oat"},
		"calendar_add": {toolkit.Args{"title": "Lunch", "start": "tomorrow 13:00", "calendar": "Home", "notes": "bring the plan"},
			"Add a calendar event: Lunch, from Sun 27 Dec 2026 13:00 to Sun 27 Dec 2026 14:00, in the calendar Home\nnotes: bring the plan"},
		"notes_add": {toolkit.Args{"title": "Plan", "body": "b", "folder": "Work"}, "Make a note: Plan, in the folder Work\n\nb"},
	} {
		tl := find(name)
		summary, pre, err := tl.Preview(agent.Agent{}, c.args)
		if err != nil || summary != c.want {
			t.Errorf("%s: %q %v", name, summary, err)
		}
		if _, err := tl.Run(context.Background(), agent.Agent{}, c.args, execution.Call{Precondition: pre}); err != nil {
			t.Errorf("%s the same day: %v", name, err)
		}
	}
	args := toolkit.Args{"title": "Milk", "due": "tomorrow 9:00"}
	event := toolkit.Args{"id": "E1", "start": "tomorrow 9:00"}
	_, pre, err := find("reminders_add").Preview(agent.Agent{}, args)
	if err != nil {
		t.Fatal(err)
	}
	f.reply = anEvent
	_, eventPre, err := find("calendar_update").Preview(agent.Agent{}, event)
	if err != nil {
		t.Fatal(err)
	}
	at = at.Add(20 * time.Minute)
	if _, err := find("reminders_add").Run(context.Background(), agent.Agent{}, args, execution.Call{Precondition: pre}); err == nil {
		t.Error("a reminder approved for one day was made for another")
	}
	if _, err := find("calendar_update").Run(context.Background(), agent.Agent{}, event, execution.Call{Precondition: eventPre}); err == nil {
		t.Error("an event approved for one day was moved to another")
	}
	if !find("calendar_list").Outside {
		t.Error("the calendar may hold invitations others sent")
	}
}
