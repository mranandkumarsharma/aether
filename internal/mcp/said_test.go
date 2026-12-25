package mcp

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"aether/internal/sandbox"
)

// startScript starts a shell script as a server and gives the error.
func startScript(t *testing.T, script string, secrets map[string]string, policy *sandbox.Policy) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := Start(ctx, Server{Name: "s", Argv: []string{"/bin/sh", "-c", script}}, secrets, nil, policy)
	if err == nil {
		c.Close()
		t.Fatal("a script that stops at once started")
	}
	return err.Error()
}

// A server that stops at once says why; that was thrown away, and the person
// saw only "broken pipe".
func TestAServerThatDoesNotStartSaysWhy(t *testing.T) {
	got := startScript(t, `printf 'error: no module\033[31m named \033[0mfoo, key %s\n' "$KEY" >&2; exit 1`, map[string]string{"KEY": "s3cret-value"}, nil)
	if !strings.Contains(got, "the server printed: error: no module") || !strings.Contains(got, "named") {
		t.Errorf("error %q", got)
	}
	if strings.Contains(got, "s3cret") || !strings.Contains(got, "[redacted]") || strings.ContainsRune(got, '\033') {
		t.Errorf("a secret or a control character is shown: %q", got)
	}
	got = startScript(t, `echo 'Operation not permitted (os error 1)' >&2; exit 2`, nil, nil)
	if !strings.Contains(got, "Aether runs servers in a sandbox") {
		t.Errorf("no word of the sandbox: %q", got)
	}
	// However much it prints, only the end is kept.
	got = startScript(t, `i=0; while [ $i -lt 3000 ]; do echo "noise line $i"; i=$((i+1)); done >&2; echo 'the real reason' >&2; exit 1`, nil, nil)
	if !strings.HasSuffix(got, "the real reason") || len(got) > shownSaid+200 {
		t.Errorf("%d bytes: %q", len(got), got)
	}
}

// uvx writes in its tool folder at every start. The folder Aether gives it must
// be one the sandbox lets it write, or no uvx server starts at all.
func TestUvxsToolFolderCanBeWrittenInTheSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" || !sandbox.Available() {
		t.Skip("needs the macOS sandbox")
	}
	policy, err := sandbox.For(t.TempDir(), sandbox.Any)
	if err != nil {
		t.Fatal(err)
	}
	got := startScript(t, `mkdir -p "$UV_TOOL_DIR" && f="$UV_TOOL_DIR/.aether-test-$$" && : > "$f" && rm "$f" && echo wrote >&2; exit 1`, nil, &policy)
	if !strings.HasSuffix(got, "the server printed: wrote") {
		t.Errorf("uvx's folder: %s", got)
	}
	// It is not the folder of the tools a person runs outside the sandbox.
	for _, v := range launcherEnv(os.Getenv("HOME")) {
		if strings.Contains(v, ".local/share") {
			t.Errorf("%s holds programs run outside the sandbox", v)
		}
	}
}
