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
	for _, tl := range Tools((&fake{}).run) {
		names = append(names, tl.Name)
		changes := !tl.ReadOnly
		if changes != (tl.Preview != nil) {
			t.Errorf("%s: a tool that changes something must show what it will do", tl.Name)
		}
		// An approval holds a precondition; the runtime refuses a call without.
		if tl.Preview != nil {
			if _, pre, _ := tl.Preview(agent.Agent{}, toolkit.Args{"title": "x", "url": "https://a.b"}); pre == "" {
				t.Errorf("%s: no precondition", tl.Name)
			}
		}
	}
	if !slices.Equal(names, Names) {
		t.Errorf("tools %v, Names %v", names, Names)
	}
	for _, read := range []string{"reminders_list", "calendar_list", "clipboard_copy", "speak"} {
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
	if s, _, err := tool(t, f, "reminders_add").Preview(agent.Agent{}, toolkit.Args{"title": "Milk", "due": "tomorrow 9:00"}); err != nil || s != "Add a reminder: Milk, due tomorrow 9:00" {
		t.Errorf("preview = %q %v", s, err)
	}
}

// TestScriptsCompile checks every script with osacompile, which reads the
// apps' dictionaries without running anything. Set AETHER_MAC_APPS=1.
func TestScriptsCompile(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("AETHER_MAC_APPS") == "" {
		t.Skip("set AETHER_MAC_APPS=1 on a Mac to compile the scripts")
	}
	for name, lines := range map[string][]string{"addReminder": addReminder, "listReminders": listReminders,
		"addEvent": addEvent, "listEvents": listEvents, "addNote": addNote, "draftMail": draftMail} {
		args := []string{"-o", filepath.Join(t.TempDir(), name+".scpt")}
		for _, l := range lines {
			args = append(args, "-e", l)
		}
		if out, err := exec.Command("/usr/bin/osacompile", args...).CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
}
