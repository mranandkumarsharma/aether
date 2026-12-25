package audit

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func open(t *testing.T) *Log {
	t.Helper()
	l, err := Open(context.Background(), filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func TestEntriesAreKeptNewestFirstAndFiltered(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	for _, e := range []Event{
		{Account: "ana", Actor: "ana", Action: SignedIn, From: "100.64.0.7"},
		{Account: "bo", Actor: "", Action: SignInFailed, Detail: "wrong name or password"},
		{Account: "bo", Actor: "agent tidy", Action: ToolRan, Detail: "files.read"},
	} {
		if err := l.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	all, err := l.List(ctx, Query{})
	if err != nil || len(all) != 3 || all[0].Action != ToolRan || all[2].From != "100.64.0.7" {
		t.Fatalf("list = %+v, %v", all, err)
	}
	bo, _ := l.List(ctx, Query{Account: "bo"})
	failed, _ := l.List(ctx, Query{Action: SignInFailed})
	older, _ := l.List(ctx, Query{Before: all[0].ID, Limit: 1})
	if len(bo) != 2 || len(failed) != 1 || len(older) != 1 || older[0].ID != all[1].ID {
		t.Errorf("filters: bo %d, failed %d, older %+v", len(bo), len(failed), older)
	}
	if err := l.Record(ctx, Event{Account: "ana"}); err == nil {
		t.Error("an entry with no action was kept")
	}
}

func TestTextIsKeptToOnePlainLine(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	l.Record(ctx, Event{Account: "ana\nadmin", Action: SignInFailed, Detail: strings.Repeat("x", 1000) + "\r\n"})
	got, _ := l.List(ctx, Query{})
	if strings.ContainsAny(got[0].Account+got[0].Detail, "\r\n") || len([]rune(got[0].Detail)) != 300 {
		t.Errorf("entry = %q / %d runes", got[0].Account, len([]rune(got[0].Detail)))
	}
}

func TestAChangedOrRemovedEntryBreaksTheChain(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	for i := 0; i < 5; i++ {
		l.Record(ctx, Event{Account: "bo", Actor: "agent tidy", Action: ToolRan, Detail: "files.read"})
	}
	if c, err := l.Verify(ctx); err != nil || !c.Intact || c.Checked != 5 {
		t.Fatalf("fresh chain: %+v, %v", c, err)
	}
	// Someone with the file hides what an agent did.
	l.db.Exec(`UPDATE events SET action = ? WHERE id = 3`, ToolRefused)
	if c, _ := l.Verify(ctx); c.Intact || c.Broken != 3 {
		t.Errorf("a changed entry went unnoticed: %+v", c)
	}
	l.db.Exec(`UPDATE events SET action = ? WHERE id = 3`, ToolRan)
	l.db.Exec(`DELETE FROM events WHERE id = 2`)
	if c, _ := l.Verify(ctx); c.Intact || c.Broken != 3 {
		t.Errorf("a removed entry went unnoticed: %+v", c)
	}
}

func TestOldEntriesArePrunedAndTheRestStillVerify(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	now := time.Now()
	l.now = func() time.Time { return now.Add(-200 * 24 * time.Hour) }
	l.Record(ctx, Event{Account: "ana", Action: SignedIn})
	l.Record(ctx, Event{Account: "ana", Action: SignedOut})
	l.now = func() time.Time { return now }
	l.Record(ctx, Event{Account: "ana", Action: SignedIn})
	if err := l.prune(ctx); err != nil {
		t.Fatal(err)
	}
	left, _ := l.List(ctx, Query{})
	if len(left) != 1 {
		t.Fatalf("kept %d entries", len(left))
	}
	if c, _ := l.Verify(ctx); !c.Intact || c.Checked != 1 {
		t.Errorf("after pruning: %+v", c)
	}
}

// The page filters by these, so one left out can never be looked for.
func TestEveryKindOfEntryCanBeFiltered(t *testing.T) {
	source, err := os.ReadFile("audit.go")
	if err != nil {
		t.Fatal(err)
	}
	block, _, _ := strings.Cut(string(source), "// Actions lists")
	kinds := regexp.MustCompile(`(?m)^\t[A-Z]\w+ += "(\w+)"$`).FindAllStringSubmatch(block, -1)
	if len(kinds) < 15 {
		t.Fatalf("found %d kinds", len(kinds))
	}
	for _, k := range kinds {
		if !slices.Contains(Actions, k[1]) {
			t.Errorf("%s is not in Actions", k[1])
		}
	}
}

// An entry made while the clock was wrong is not pruned from the middle: that
// would look like tampering.
func TestAWrongClockDoesNotBreakTheChain(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	now := time.Now()
	for _, at := range []time.Time{now, now.Add(-400 * 24 * time.Hour), now} {
		l.now = func() time.Time { return at }
		if err := l.Record(ctx, Event{Account: "ana", Action: SignedIn}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.prune(ctx); err != nil {
		t.Fatal(err)
	}
	if c, err := l.Verify(ctx); err != nil || !c.Intact || c.Checked != 3 {
		t.Errorf("verify = %+v, %v", c, err)
	}
}
