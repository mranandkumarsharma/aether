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

	code := s.NewCode(false)
	now = now.Add(codeLifetime)
	if _, ok := s.Redeem(code); ok {
		t.Fatal("redeemed an expired code")
	}
	session, ok := s.Redeem(s.NewCode(false))
	if _, valid := s.Check(session); !ok || !valid {
		t.Fatal("could not sign in")
	}
	now = now.Add(sessionLifetime)
	if _, valid := s.Check(session); valid {
		t.Fatal("session did not expire")
	}
	if admin, _ := s.Check(session); admin {
		t.Fatal("an ordinary session is not an admin")
	}
	privileged, _ := s.Redeem(s.NewCode(true))
	if admin, ok := s.Check(privileged); !admin || !ok {
		t.Fatal("admin session")
	}
	for range maxEntries * 2 {
		now = now.Add(time.Millisecond)
		s.NewCode(false)
	}
	if len(s.codes) > maxEntries {
		t.Fatalf("%d codes kept", len(s.codes))
	}
}
