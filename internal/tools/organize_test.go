package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
)

// organizer returns an agent that may read and change "work", and may change
// but not read "private".
func organizer(t *testing.T) (env, agent.Agent) {
	t.Helper()
	e := newEnv(t)
	work, private := filepath.Join(e.base, "work"), filepath.Join(e.base, "private")
	write(t, filepath.Join(work, "a.txt"), "alpha")
	write(t, filepath.Join(work, "taken.txt"), "keep me")
	write(t, filepath.Join(work, "sub", "Report.PDF"), "x")
	write(t, filepath.Join(work, ".env"), "TOKEN=hidden")
	write(t, filepath.Join(private, "key.txt"), "secret")
	write(t, filepath.Join(e.base, "outside.txt"), "outside")
	if err := os.Symlink(filepath.Join(e.base, "outside.txt"), filepath.Join(work, "link")); err != nil {
		t.Fatal(err)
	}
	// No test may touch the real Trash.
	e.r.Trash.Dir = filepath.Join(e.base, "trash")
	if err := os.Mkdir(e.r.Trash.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	a := e.agent(t, agent.Agent{
		Tools:        []string{"list_files", "find_files", "make_folder", "move_file", "trash_file"},
		AllowedPaths: []string{work},
		WritePaths:   []string{work, private},
	})
	return e, a
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMakeFolderAndMove(t *testing.T) {
	e, a := organizer(t)
	if _, err := e.call(t, a, "make_folder", `{"path":"work/done"}`); err != nil {
		t.Fatal(err)
	}
	args := `{"from":"work/a.txt","to":"work/done/b.txt"}`
	summary, _, err := e.r.Preview(context.Background(), a, "move_file", args)
	if err != nil || summary != "Move file work/a.txt (5 bytes)\nto work/done/b.txt" {
		t.Fatalf("preview = %q, %v", summary, err)
	}
	if _, err := e.call(t, a, "move_file", args); err != nil {
		t.Fatal(err)
	}
	if got := content(t, filepath.Join(e.base, "work", "done", "b.txt")); got != "alpha" {
		t.Fatalf("moved content = %q", got)
	}
	if got := e.r.Observe(a, "move_file", args); got != "work/a.txt does not exist; work/done/b.txt exists" {
		t.Errorf("observe = %q", got)
	}
	// A file may move into a folder the agent cannot read, never out of one.
	if _, err := e.call(t, a, "move_file", `{"from":"work/done/b.txt","to":"private/b.txt"}`); err != nil {
		t.Error(err)
	}
	if _, err := e.call(t, a, "move_file", `{"from":"private/key.txt","to":"work/key.txt"}`); err == nil {
		t.Error("moved a file out of a folder the agent may not read")
	}
}

func TestOrganizingThatIsRefused(t *testing.T) {
	e, a := organizer(t)
	for _, call := range [][2]string{
		{"make_folder", `{"path":"work"}`},
		{"make_folder", `{"path":"work/sub"}`},
		{"make_folder", `{"path":"work/.git"}`},
		{"make_folder", `{"path":"work/none/new"}`},
		{"make_folder", `{"path":"work/../new"}`},
		{"make_folder", `{"path":"work/new‮cod"}`},
		{"move_file", `{"from":"work/a.txt","to":"work/taken.txt"}`},
		{"move_file", `{"from":"work/a.txt","to":"work/sub"}`},
		{"move_file", `{"from":"work/a.txt","to":"work/.zshrc"}`},
		{"move_file", `{"from":"work/a.txt","to":"work/../a.txt"}`},
		{"move_file", `{"from":"work/a.txt","to":"work/link"}`},
		{"move_file", `{"from":"work/a.txt","to":"elsewhere/a.txt"}`},
		{"move_file", `{"from":"work/.env","to":"work/env.txt"}`},
		{"move_file", `{"from":"work/link","to":"work/copy.txt"}`},
		{"move_file", `{"from":"work/sub","to":"work/sub2"}`},
		{"trash_file", `{"path":"work/.env"}`},
		{"trash_file", `{"path":"work/link"}`},
		{"trash_file", `{"path":"work/sub"}`},
		{"trash_file", `{"path":"work"}`},
		{"trash_file", `{"path":"outside.txt"}`},
	} {
		if summary, _, err := e.r.Preview(context.Background(), a, call[0], call[1]); err == nil {
			t.Errorf("%s %s: offered for approval: %s", call[0], call[1], summary)
		}
	}
	// Moving needs read access, so an agent without any is refused outright.
	blind := agent.Agent{Tools: []string{"move_file"}, WritePaths: a.WritePaths}
	if err := e.r.Prepare(&blind); err == nil {
		t.Error("move_file was granted without read access")
	}
	// None of the changing tools runs without approval.
	for name, args := range map[string]string{
		"make_folder": `{"path":"work/new"}`,
		"move_file":   `{"from":"work/a.txt","to":"work/new.txt"}`,
		"trash_file":  `{"path":"work/a.txt"}`,
	} {
		if _, err := e.r.Invoke(context.Background(), a, execution.Call{Name: name, Arguments: args}); err == nil {
			t.Errorf("%s ran without approval", name)
		}
	}
}

func TestApprovalDoesNotCoverALaterChange(t *testing.T) {
	e, a := organizer(t)
	ctx := context.Background()
	file := filepath.Join(e.base, "work", "a.txt")
	for name, args := range map[string]string{
		"move_file":  `{"from":"work/a.txt","to":"work/new.txt"}`,
		"trash_file": `{"path":"work/a.txt"}`,
	} {
		write(t, file, "approved")
		_, pre, err := e.r.Preview(ctx, a, name, args)
		if err != nil {
			t.Fatal(err)
		}
		write(t, file, "rewritten afterwards")
		if _, err := e.r.Invoke(ctx, a, execution.Call{Name: name, Arguments: args, Precondition: pre}); err == nil {
			t.Errorf("%s acted on a changed file", name)
		}
		if content(t, file) != "rewritten afterwards" {
			t.Fatalf("%s moved the file anyway", name)
		}
	}

	// A destination taken after approval is not replaced.
	args := `{"from":"work/a.txt","to":"work/new.txt"}`
	_, pre, err := e.r.Preview(ctx, a, "move_file", args)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(e.base, "work", "new.txt"), "theirs")
	if _, err := e.r.Invoke(ctx, a, execution.Call{Name: "move_file", Arguments: args, Precondition: pre}); err == nil {
		t.Error("replaced a file created after approval")
	}
	if content(t, filepath.Join(e.base, "work", "new.txt")) != "theirs" {
		t.Fatal("the new file was overwritten")
	}

	// Cancelled before it starts, nothing happens.
	_, pre, err = e.r.Preview(ctx, a, "trash_file", `{"path":"work/a.txt"}`)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = e.r.Invoke(cancelled, a, execution.Call{Name: "trash_file", Arguments: `{"path":"work/a.txt"}`, Precondition: pre})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled call = %v", err)
	}
	content(t, file)
}

func TestTrashKeepsEveryFile(t *testing.T) {
	e, a := organizer(t)
	file := filepath.Join(e.base, "work", "a.txt")
	for _, text := range []string{"first", "second", "third"} {
		write(t, file, text)
		if _, err := e.call(t, a, "trash_file", `{"path":"work/a.txt"}`); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("the file is still there")
		}
	}
	for name, want := range map[string]string{"a.txt": "first", "a 2.txt": "second", "a 3.txt": "third"} {
		if got := content(t, filepath.Join(e.r.Trash.Dir, name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	// macOS lets files into the real Trash but does not let it be opened.
	if err := os.Chmod(e.r.Trash.Dir, 0o300); err != nil {
		t.Fatal(err)
	}
	write(t, file, "unopenable")
	if _, err := e.call(t, a, "trash_file", `{"path":"work/a.txt"}`); err != nil {
		t.Error(err)
	}
	if err := os.Chmod(e.r.Trash.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := content(t, filepath.Join(e.r.Trash.Dir, "a 4.txt")); got != "unopenable" {
		t.Errorf("a 4.txt = %q", got)
	}

	// Without a Trash, nothing is removed.
	write(t, file, "stays")
	e.r.Trash.Dir = filepath.Join(e.base, "no-trash")
	if _, err := e.call(t, a, "trash_file", `{"path":"work/a.txt"}`); err == nil {
		t.Error("removed a file with nowhere to put it")
	}
	content(t, file)
}

func TestFindFiles(t *testing.T) {
	e, a := organizer(t)
	for args, want := range map[string]string{
		`{"name":"report"}`:                    "work/sub/Report.PDF",
		`{"name":"*.pdf"}`:                     "work/sub/Report.PDF",
		`{"name":"SUB"}`:                       "work/sub/",
		`{"name":"*.pdf","path":"work/sub"}`:   "work/sub/Report.PDF",
		`{"name":"env"}`:                       "[no matches]",
		`{"name":"link"}`:                      "[no matches]",
		`{"name":"key"}`:                       "[no matches]",
		`{"name":"outside"}`:                   "[no matches]",
		`{"name":"a.txt","path":"work/a.txt"}`: "work/a.txt",
	} {
		if out, err := e.call(t, a, "find_files", args); err != nil || out != want {
			t.Errorf("find %s = %q, %v; want %q", args, out, err, want)
		}
	}
	for _, args := range []string{`{"name":""}`, `{"name":"["}`, `{"name":"a","path":"private"}`, `{"name":"a","path":"work/.env"}`} {
		if out, err := e.call(t, a, "find_files", args); err == nil {
			t.Errorf("find %s returned %q", args, out)
		}
	}
}

func TestCurrentTime(t *testing.T) {
	e := newEnv(t)
	a := e.agent(t, agent.Agent{Tools: []string{"current_time"}})
	if _, _, ask, _ := e.r.Info(a, "current_time"); ask {
		t.Error("reading the clock needs no approval")
	}
	for args, offset := range map[string]string{`{}`: "", `{"timezone":"Asia/Kolkata"}`: "+05:30"} {
		out, err := e.call(t, a, "current_time", args)
		if err != nil {
			t.Fatal(err)
		}
		_, stamp, _ := strings.Cut(out, "\n")
		at, err := time.Parse(time.RFC3339, stamp)
		if err != nil || time.Since(at).Abs() > time.Minute || !strings.HasSuffix(stamp, offset) {
			t.Errorf("time %s = %q, %v", args, out, err)
		}
	}
	for _, zone := range []string{"Mars/Base", "../../etc/passwd", "/etc/passwd"} {
		if out, err := e.call(t, a, "current_time", `{"timezone":"`+zone+`"}`); err == nil {
			t.Errorf("%s = %q", zone, out)
		}
	}
}

func TestNotifyIsABuiltInThatNeedsNoApproval(t *testing.T) {
	e := newEnv(t)
	a := e.agent(t, agent.Agent{Tools: []string{"notify"}})
	if _, readOnly, ask, found := e.r.Info(a, "notify"); !found || !readOnly || ask {
		t.Errorf("notify: found %v, read-only %v, ask %v", found, readOnly, ask)
	}
	// An agent that was not given the tool cannot use it.
	other := e.agent(t, agent.Agent{Tools: []string{"current_time"}})
	if _, err := e.call(t, other, "notify", `{"message":"hi"}`); err == nil {
		t.Error("an agent without the tool used it")
	}
}
