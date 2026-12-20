package ui

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// scripts returns the page's scripts by their path under static/.
func scripts(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := fs.WalkDir(static, "static", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(name) != ".js" {
			return err
		}
		data, err := static.ReadFile(name)
		out[strings.TrimPrefix(name, "static/")] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Text from models and tools must never be parsed as HTML or code.
func TestScriptsNeverParseText(t *testing.T) {
	for name, script := range scripts(t) {
		for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "Function("} {
			if strings.Contains(script, sink) {
				t.Errorf("%s uses %s", name, sink)
			}
		}
	}
}

// The layers of the page: a script may import only from the layers listed for
// its own folder. Screens do not import one another.
func TestScriptLayers(t *testing.T) {
	allowed := map[string][]string{
		".":     {"core", "views"},
		"core":  {"core"},
		"parts": {"core", "parts"},
		"views": {"core", "parts"},
	}
	imports := regexp.MustCompile(`(?m)^(?:import|export)\b[^"';]*?\bfrom\s+"([^"]+)"`)
	files := scripts(t)
	for name, script := range files {
		layer := path.Dir(name)
		for _, m := range imports.FindAllStringSubmatch(script, -1) {
			target := path.Join(layer, m[1])
			if _, found := files[target]; !found {
				t.Errorf("%s imports %q, which does not exist", name, m[1])
			}
			if !slices.Contains(allowed[layer], path.Dir(target)) {
				t.Errorf("%s must not import %s", name, target)
			}
		}
	}
}

func TestExpiryAndBounds(t *testing.T) {
	s := NewSessions()
	now := time.Now()
	s.now = func() time.Time { return now }

	code := s.NewCode("owner", false)
	now = now.Add(codeLifetime)
	if _, ok := s.Redeem(code); ok {
		t.Fatal("redeemed an expired code")
	}
	session, ok := s.Redeem(s.NewCode("owner", false))
	if who, valid := s.Check(session); !ok || !valid || who.User != "owner" || who.Admin {
		t.Fatalf("could not sign in: %+v", who)
	}
	if _, again := s.Redeem(code); again {
		t.Fatal("a code worked twice")
	}
	now = now.Add(sessionLifetime)
	if _, valid := s.Check(session); valid {
		t.Fatal("session did not expire")
	}
	privileged, _ := s.Redeem(s.NewCode("owner", true))
	if who, ok := s.Check(privileged); !who.Admin || !ok {
		t.Fatal("admin session")
	}
	for range maxEntries * 2 {
		now = now.Add(time.Millisecond)
		s.NewCode("owner", false)
	}
	if len(s.codes) > maxEntries {
		t.Fatalf("%d codes kept", len(s.codes))
	}
}

func TestSessionsKnowTheirUserAndCanEnd(t *testing.T) {
	s := NewSessions()
	ana1, ana2, bo := s.Start("ana", false), s.Start("ana", false), s.Start("bo", true)
	if who, ok := s.Check(bo); !ok || who != (Session{User: "bo", Admin: true}) {
		t.Fatalf("bo = %+v", who)
	}
	s.End(ana1)
	if _, ok := s.Check(ana1); ok {
		t.Fatal("an ended session still works")
	}
	if _, ok := s.Check(ana2); !ok {
		t.Fatal("ending one session ended another")
	}
	s.NewCode("ana", false)
	s.EndFor("ana")
	if _, ok := s.Check(ana2); ok {
		t.Fatal("a user's sessions outlived EndFor")
	}
	if len(s.codes) != 0 {
		t.Fatal("a user's codes outlived EndFor")
	}
	if _, ok := s.Check(bo); !ok {
		t.Fatal("EndFor ended someone else's session")
	}
}
