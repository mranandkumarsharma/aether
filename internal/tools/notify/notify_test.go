package notify

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

func call(t *testing.T, send Send, args toolkit.Args) (string, error) {
	t.Helper()
	tools := Tools(send)
	if len(tools) != 1 || tools[0].Name != "notify" {
		t.Fatalf("tools = %+v", tools)
	}
	if tools[0].NeedsApproval(agent.Agent{}) {
		t.Fatal("a notification needs no approval")
	}
	return tools[0].Run(context.Background(), agent.Agent{}, args, execution.Call{})
}

func TestNotifySendsTidiedText(t *testing.T) {
	var title, message string
	send := func(_ context.Context, ti, m string) error { title, message = ti, m; return nil }
	out, err := call(t, send, toolkit.Args{"message": "  It failed\x07 at step two \n", "title": "Nightly\x1b[31m"})
	if err != nil || out != "Notification shown." || title != "Nightly[31m" || message != "It failed at step two" {
		t.Fatalf("out %q, title %q, message %q, %v", out, title, message, err)
	}
	if _, err := call(t, send, toolkit.Args{"message": "hi"}); err != nil || title != "Aether" {
		t.Fatalf("default title = %q, %v", title, err)
	}
}

func TestNotifyRefusesWhatItCannotShow(t *testing.T) {
	called := false
	send := func(context.Context, string, string) error { called = true; return nil }
	for name, args := range map[string]toolkit.Args{
		"empty":         {"message": ""},
		"only spaces":   {"message": " \n\t "},
		"too long":      {"message": strings.Repeat("x", maxMessage+1)},
		"a long title":  {"message": "hi", "title": strings.Repeat("x", maxTitle+1)},
		"only controls": {"message": "\x00\x01"},
	} {
		if _, err := call(t, send, args); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if called {
		t.Error("something was shown")
	}
	if _, err := call(t, func(context.Context, string, string) error { return context.Canceled }, toolkit.Args{"message": "hi"}); err == nil {
		t.Error("a failure to show was hidden")
	}
}

// Text is passed to the script as arguments, so that nothing in it can become
// part of the script, and text that starts with a dash is still text. This runs
// a script that returns its arguments instead of showing a notification.
func TestTextReachesTheScriptUnchanged(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("osascript is on macOS")
	}
	echo := []string{"on run argv", "return (item 1 of argv) & \"|\" & (item 2 of argv)", "end run"}
	for _, message := range []string{`-e "do shell script \"touch /tmp/x\""`, `"quoted" \ and 'single'`, "-x", "line\nbreak"} {
		out, err := exec.Command("/usr/bin/osascript", osascriptArgs(echo, message, "-title")...).Output()
		if err != nil {
			t.Fatalf("%q: %v", message, err)
		}
		if got, want := strings.TrimSuffix(string(out), "\n"), message+"|-title"; got != want {
			t.Errorf("sent %q, the script got %q", message, got)
		}
	}
}
