package mac

import (
	"context"
	"slices"
	"strings"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

// replies answers each run with the next reply, and records what each was given.
type replies struct {
	out   []string
	given [][]string
}

func (r *replies) run(_ context.Context, _ string, args ...string) (string, error) {
	r.given = append(r.given, args[slices.Index(args, "--")+1:])
	if len(r.out) == 0 {
		return "", nil
	}
	next := r.out[0]
	r.out = r.out[1:]
	return next, nil
}

func eventCall(t *testing.T, r *replies, name string, args toolkit.Args) (summary string, out string, err error) {
	t.Helper()
	var tl toolkit.Tool
	for _, x := range Tools(r.run) {
		if x.Name == name {
			tl = x
		}
	}
	summary, pre, err := tl.Preview(agent.Agent{}, args)
	if err != nil {
		return "", "", err
	}
	out, err = tl.Run(context.Background(), agent.Agent{}, args, execution.Call{Precondition: pre})
	return summary, out, err
}

func TestAnEventIsChangedAsShownAndOnlyIfItIsAsItWas(t *testing.T) {
	r := &replies{out: []string{anEvent, anEvent, "ok"}}
	summary, out, err := eventCall(t, r, "calendar_update", toolkit.Args{"id": "E1", "start": "2026-12-22 14:00", "notes": "room 4"})
	if err != nil {
		t.Fatal(err)
	}
	want := "Change the event \"Stand-up\" (Work), Tue 22 Dec 09:00–09:30:\ntime: Tue 22 Dec 14:00–14:30\nnotes: room 4"
	if summary != want {
		t.Errorf("summary\n%s\nwant\n%s", summary, want)
	}
	if out != `Changed the event to "Stand-up", Tue 22 Dec 14:00–14:30.` {
		t.Errorf("out %q", out)
	}
	// The event keeps its length, its title, and gets the new notes.
	if got := r.given[2]; !slices.Equal(got, []string{"E1", "Stand-up", "room 4", "0", "2026", "12", "22", "14", "0", "2026", "12", "22", "14", "30"}) {
		t.Errorf("given %q", got)
	}

	// Changed in Calendar after it was approved: nothing is done.
	r = &replies{out: []string{anEvent, strings.Replace(anEvent, "09:30", "10:00", 1)}}
	if _, _, err := eventCall(t, r, "calendar_update", toolkit.Args{"id": "E1", "title": "Sync"}); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Errorf("changed event: %v", err)
	}
	if len(r.given) != 2 {
		t.Errorf("ran %d scripts", len(r.given))
	}

	for name, c := range map[string]struct {
		event string
		args  toolkit.Args
		want  string
	}{
		"repeats":     {strings.Replace(anEvent, "\x1f0\x1f0", "\x1f1\x1f0", 1), toolkit.Args{"id": "E1", "title": "x"}, "repeats"},
		"all day":     {strings.Replace(anEvent, "\x1f0\x1f0", "\x1f0\x1f1", 1), toolkit.Args{"id": "E1", "start": "2026-12-23 09:00"}, "all day"},
		"nothing":     {anEvent, toolkit.Args{"id": "E1"}, "give a new"},
		"end first":   {anEvent, toolkit.Args{"id": "E1", "end": "2026-12-22 08:00"}, "after the start"},
		"no id":       {anEvent, toolkit.Args{"title": "x"}, "id"},
		"no event":    {"", toolkit.Args{"id": "E9", "title": "x"}, "no event"},
		"bad answers": {"Work\x1fx", toolkit.Args{"id": "E1", "title": "x"}, "no event"},
	} {
		if _, _, err := eventCall(t, &replies{out: []string{c.event}}, "calendar_update", c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnEventIsDeletedAsShown(t *testing.T) {
	r := &replies{out: []string{anEvent, anEvent, "ok"}}
	summary, out, err := eventCall(t, r, "calendar_delete", toolkit.Args{"id": "E1"})
	if err != nil {
		t.Fatal(err)
	}
	if summary != `Delete the event "Stand-up" (Work), Tue 22 Dec 09:00–09:30.` || !strings.HasPrefix(out, "Deleted") {
		t.Errorf("%q %q", summary, out)
	}
	if !slices.Equal(r.given[2], []string{"E1"}) {
		t.Errorf("given %q", r.given[2])
	}
	// Gone by the time it ran.
	r = &replies{out: []string{anEvent, ""}}
	if _, _, err := eventCall(t, r, "calendar_delete", toolkit.Args{"id": "E1"}); err == nil {
		t.Error("deleted an event that is gone")
	}
}

func TestFreeTimeIsTheGapsBetweenEvents(t *testing.T) {
	day := strings.Join([]string{
		"2026-12-22 10:30\x1f2026-12-22 12:00\x1f0",
		"2026-12-22 10:00\x1f2026-12-22 11:00\x1f0",
		"2026-12-22 00:00\x1f2026-12-23 00:00\x1f1", // all day: not busy
		"2026-12-22 12:10\x1f2026-12-22 12:30\x1f0", // leaves 10 minutes
		"2026-12-22 17:45\x1f2026-12-22 19:00\x1f0",
	}, "\x1e")
	f := &fake{reply: day}
	out, err := call(t, f, "calendar_free", toolkit.Args{"day": "2026-12-22"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Free on Tue 22 Dec: 09:00–10:00 (1 h), 12:30–17:45 (5 h 15 min)."; out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
	if !slices.Equal(f.given(), []string{"2026", "12", "22"}) {
		t.Errorf("given %q", f.given())
	}
	out, _ = call(t, &fake{reply: day}, "calendar_free", toolkit.Args{"day": "2026-12-22", "from": "10:00", "to": "12:00", "minutes": float64(15)})
	if out != "No free time of 15 min on Tue 22 Dec between 10:00 and 12:00." {
		t.Errorf("busy: %q", out)
	}
	for _, bad := range []toolkit.Args{{"from": "18:00", "to": "9:00"}, {"from": "noon"}, {"minutes": float64(2)}, {"day": "someday"}} {
		if _, err := call(t, &fake{}, "calendar_free", bad); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}
