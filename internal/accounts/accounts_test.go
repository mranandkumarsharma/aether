package accounts

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"aether/internal/agent"
	"aether/internal/tools/mac"
	"aether/internal/tools/mail"
)

// fast is an account store with cheap hashing, for tests.
func fast(t *testing.T) *Store {
	t.Helper()
	s, err := open(context.Background(), filepath.Join(t.TempDir(), "accounts.db"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAccountsSignInAndManage(t *testing.T) {
	ctx := context.Background()
	s := fast(t)

	// The owner is there from the start, an admin, with no password yet.
	all, err := s.List(ctx)
	if err != nil || len(all) != 1 || all[0].Name != Owner || !all[0].Admin() || all[0].HasPassword {
		t.Fatalf("accounts = %+v, %v", all, err)
	}
	if _, err := s.Verify(ctx, Owner, ""); !errors.Is(err, ErrBadLogin) {
		t.Fatalf("the owner signed in with no password: %v", err)
	}

	ana, err := s.Add(ctx, "ana", "correct horse battery", RoleMember)
	if err != nil || ana.Admin() || !ana.HasPassword {
		t.Fatalf("ana = %+v, %v", ana, err)
	}
	if _, err := s.Add(ctx, "ana", "another long password", RoleAdmin); !errors.Is(err, ErrExists) {
		t.Fatalf("added a second ana: %v", err)
	}
	for why, add := range map[string]func() error{
		"short password": func() error { _, err := s.Add(ctx, "bo", "short", RoleMember); return err },
		"bad name":       func() error { _, err := s.Add(ctx, "Bo Jones", "a long enough password", RoleMember); return err },
		"bad role":       func() error { _, err := s.Add(ctx, "bo", "a long enough password", "boss"); return err },
		"long password":  func() error { _, err := s.Add(ctx, "bo", strings.Repeat("x", 300), RoleMember); return err },
	} {
		if err := add(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", why, err)
		}
	}

	// Signing in: only the right password, and every refusal looks the same.
	if u, err := s.Verify(ctx, "ana", "correct horse battery"); err != nil || u.Name != "ana" {
		t.Fatalf("ana could not sign in: %+v, %v", u, err)
	}
	for _, c := range [][2]string{{"ana", "wrong horse battery"}, {"nobody", "correct horse battery"}, {"ana", ""}} {
		if _, err := s.Verify(ctx, c[0], c[1]); !errors.Is(err, ErrBadLogin) {
			t.Errorf("%v: %v", c, err)
		}
	}
	if err := s.SetPassword(ctx, "ana", "a brand new password"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx, "ana", "correct horse battery"); !errors.Is(err, ErrBadLogin) {
		t.Error("the old password still works")
	}
	if err := s.SetDisabled(ctx, "ana", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx, "ana", "a brand new password"); !errors.Is(err, ErrBadLogin) {
		t.Error("a disabled account signed in")
	}

	// The owner stays: an admin, enabled, present.
	if err := s.SetRole(ctx, Owner, RoleMember); !errors.Is(err, ErrInvalid) {
		t.Errorf("the owner became a member: %v", err)
	}
	if err := s.SetDisabled(ctx, Owner, true); !errors.Is(err, ErrInvalid) {
		t.Errorf("the owner was disabled: %v", err)
	}
	if err := s.Remove(ctx, Owner); !errors.Is(err, ErrInvalid) {
		t.Errorf("the owner was removed: %v", err)
	}
	if err := s.SetPassword(ctx, Owner, "the owner's password"); err != nil {
		t.Fatal(err)
	}
	if u, err := s.Verify(ctx, Owner, "the owner's password"); err != nil || !u.Admin() {
		t.Fatalf("the owner could not sign in: %+v, %v", u, err)
	}

	if err := s.SetRole(ctx, "ana", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.Get(ctx, "ana"); !u.Admin() || !u.Disabled {
		t.Errorf("ana = %+v", u)
	}
	if err := s.Remove(ctx, "ana"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "ana"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ana is still there: %v", err)
	}
	if err := s.SetPassword(ctx, "ana", "whatever password"); !errors.Is(err, ErrNotFound) {
		t.Errorf("changed a removed account: %v", err)
	}
}

func TestPasswordsAreStoredHashedAndSalted(t *testing.T) {
	a, err := hash("the same password", 1000)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := hash("the same password", 1000)
	if a == b || strings.Contains(a, "the same password") || !strings.HasPrefix(a, "pbkdf2-sha256$1000$") {
		t.Fatalf("hashes %q and %q", a, b)
	}
	if !matches(a, "the same password") || matches(a, "the same passworD") || matches("garbage", "x") {
		t.Error("matching is wrong")
	}
	// Real accounts use the advised work factor.
	if iterations < 600_000 {
		t.Errorf("iterations = %d", iterations)
	}
}

func TestGrantsDecideWhatAMembersAgentsReach(t *testing.T) {
	base := t.TempDir()
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	docs, out, other := filepath.Join(base, "docs"), filepath.Join(base, "out"), filepath.Join(base, "other")
	for _, d := range []string{docs, filepath.Join(docs, "sub"), out, other} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A link inside a granted folder that points outside it grants nothing.
	if err := os.Symlink(other, filepath.Join(docs, "escape")); err != nil {
		t.Fatal(err)
	}
	g := Grants{Read: []string{docs}, Write: []string{out}, Hosts: []string{"example.com"},
		Commands: []agent.Command{{Name: "ls", Argv: []string{"/bin/ls", "-l"}}}}
	if err := g.Check(); err != nil {
		t.Fatal(err)
	}
	for why, a := range map[string]agent.Agent{
		"a granted folder":      {AllowedPaths: []string{filepath.Join(docs, "sub")}},
		"reading a write grant": {AllowedPaths: []string{out}},
		"writing a write grant": {WritePaths: []string{out}},
		"a granted site":        {Options: agent.Options{Hosts: []string{"EXAMPLE.com"}}},
		"a granted command":     {Options: agent.Options{Commands: []agent.Command{{Name: "ls", Argv: []string{"/bin/ls", "-l"}}}, CommandDir: docs}},
		"remembering":           {Tools: []string{"remember", "current_time"}},
	} {
		if err := g.Allow(a); err != nil {
			t.Errorf("%s: %v", why, err)
		}
	}
	for why, a := range map[string]agent.Agent{
		"another folder":          {AllowedPaths: []string{other}},
		"through a link":          {AllowedPaths: []string{filepath.Join(docs, "escape")}},
		"writing a read grant":    {WritePaths: []string{docs}},
		"another site":            {Options: agent.Options{Hosts: []string{"evil.example"}}},
		"a changed command":       {Options: agent.Options{Commands: []agent.Command{{Name: "ls", Argv: []string{"/bin/ls", "-R", "/"}}}}},
		"notifications":           {Tools: []string{"notify"}},
		"Python tools":            {Custom: []agent.CustomTool{{Name: "x"}}},
		"MCP tools":               {Options: agent.Options{MCP: []agent.MCPTool{{Server: "s", Tool: "t"}}}},
		"a skills folder outside": {Options: agent.Options{SkillsDir: other}},
	} {
		if err := g.Allow(a); err == nil {
			t.Errorf("%s: allowed", why)
		}
	}
	if err := g.AllowFolder(filepath.Join(docs, "sub")); err != nil {
		t.Errorf("watching a granted folder: %v", err)
	}
	if err := g.AllowFolder(other); err == nil {
		t.Error("watched a folder not granted")
	}
	g.Notify = true
	if err := g.Allow(agent.Agent{Tools: []string{"notify"}}); err != nil {
		t.Errorf("notify, granted: %v", err)
	}
	// Running code is for admins, whatever is granted.
	if err := g.Allow(agent.Agent{Tools: []string{"run_python"}}); err == nil {
		t.Error("a member's agent may run code")
	}
	for why, bad := range map[string]Grants{
		"relative":     {Read: []string{"docs"}},
		"the disk":     {Read: []string{"/"}},
		"a url":        {Hosts: []string{"https://example.com"}},
		"no program":   {Commands: []agent.Command{{Name: "ls"}}},
		"bare program": {Commands: []agent.Command{{Name: "ls", Argv: []string{"ls"}}}},
	} {
		if err := bad.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", why, err)
		}
	}
}

func TestGrantsAreKeptAndOldDatabasesGainThem(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "accounts.db")
	// A database from before grants existed.
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE users (name TEXT PRIMARY KEY, role TEXT NOT NULL, password TEXT NOT NULL DEFAULT '',
		disabled INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
		INSERT INTO users (name, role, created_at) VALUES ('owner', 'admin', 1), ('bo', 'member', 2)`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	s, err := open(ctx, path, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	bo, err := s.Get(ctx, "bo")
	if err != nil || len(bo.Grants.Read) != 0 {
		t.Fatalf("bo = %+v, %v", bo, err)
	}
	want := Grants{Read: []string{"/Users/bo/Documents"}, Hosts: []string{"example.com"}, Notify: true}
	if err := s.SetGrants(ctx, "bo", want); err != nil {
		t.Fatal(err)
	}
	bo, _ = s.Get(ctx, "bo")
	if !reflect.DeepEqual(bo.Grants, want) {
		t.Errorf("grants = %+v", bo.Grants)
	}
	if err := s.SetGrants(ctx, "nobody", want); !errors.Is(err, ErrNotFound) {
		t.Errorf("grants for nobody: %v", err)
	}
}

func TestTheMacsAppsAreForAdmins(t *testing.T) {
	names := slices.Concat(mac.Names, mail.Names)
	if !slices.Equal(macTools, names) {
		t.Fatalf("macTools %v, the tools %v", macTools, names)
	}
	g := Grants{Notify: true}
	for _, name := range names {
		if err := g.Allow(agent.Agent{Tools: []string{name}}); err == nil {
			t.Errorf("a member's agent may use %s", name)
		}
	}
}
