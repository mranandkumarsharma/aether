package workflow

import (
	"testing"
	"time"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("no time zone data for %s: %v", name, err)
	}
	return loc
}

func TestCronNextTimes(t *testing.T) {
	utc := time.UTC
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, utc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct{ expr, after, want string }{
		{"* * * * *", "2026-12-12 09:00", "2026-12-12 09:01"},
		{"*/15 * * * *", "2026-12-12 09:00", "2026-12-12 09:15"},
		{"*/15 * * * *", "2026-12-12 09:50", "2026-12-12 10:00"},
		{"0 9 * * *", "2026-12-12 09:00", "2026-12-13 09:00"},
		{"0 9 * * *", "2026-12-12 08:59", "2026-12-12 09:00"},
		// 12 December 2026 is a Saturday.
		{"0 9 * * MON-FRI", "2026-12-12 09:00", "2026-12-14 09:00"},
		{"30 8 * * 1,3,5", "2026-12-12 12:00", "2026-12-14 08:30"},
		{"0 0 1 * *", "2026-12-12 12:00", "2027-01-01 00:00"},
		{"0 0 1 jan *", "2026-12-12 12:00", "2027-01-01 00:00"},
		{"0 12 * * 7", "2026-12-12 12:00", "2026-12-13 12:00"},
		{"0 12 * * 0", "2026-12-12 12:00", "2026-12-13 12:00"},
		{"10-12/2 3 * * *", "2026-12-12 03:10", "2026-12-12 03:12"},
		{"5/20 * * * *", "2026-12-12 09:00", "2026-12-12 09:05"},
		// The 29th of February comes only in a leap year.
		{"0 0 29 2 *", "2026-12-12 00:00", "2028-02-29 00:00"},
		// A day of the month and a day of the week together mean either.
		{"0 0 13 * FRI", "2026-12-12 12:00", "2026-12-13 00:00"},
		{"0 0 13 * FRI", "2026-12-14 00:00", "2026-12-18 00:00"},
		// With one of them `*`, both must hold.
		{"0 0 */13 * MON", "2026-12-12 12:00", "2026-12-14 00:00"},
	} {
		s, err := ParseCron(c.expr)
		if err != nil {
			t.Errorf("%q: %v", c.expr, err)
			continue
		}
		if got, ok := s.Next(at(c.after), utc); !ok || !got.Equal(at(c.want)) {
			t.Errorf("%q after %s = %s, want %s", c.expr, c.after, got.Format("2006-01-02 15:04"), c.want)
		}
	}
}

func TestCronRefusesWhatItCannotRead(t *testing.T) {
	for _, expr := range []string{
		"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *", "* * * 13 *",
		"* * * * 8", "a * * * *", "*/0 * * * *", "5-1 * * * *", "1-2-3 * * * *", "*/x * * * *", "1,,2 * * * *", "@daily",
	} {
		if _, err := ParseCron(expr); err == nil {
			t.Errorf("%q was accepted", expr)
		}
	}
	// It reads fine, but there is no 30 February.
	s, err := ParseCron("0 0 30 2 *")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Next(time.Now(), time.UTC); ok {
		t.Error("found a 30 February")
	}
}

func TestCronFollowsTheClockOfItsZone(t *testing.T) {
	london := zone(t, "Europe/London")
	s, err := ParseCron("30 1 * * *")
	if err != nil {
		t.Fatal(err)
	}
	// On 29 March 2026 the clocks went from 01:00 to 02:00, so there was no
	// 01:30 that day. The day is skipped, not moved to another time.
	first, _ := s.Next(time.Date(2026, 3, 28, 12, 0, 0, 0, london), london)
	if want := time.Date(2026, 3, 30, 1, 30, 0, 0, london); !first.Equal(want) {
		t.Fatalf("first = %s, want %s", first, want)
	}
	// On 25 October the clocks went back, and 01:30 came twice. It fires once.
	before := time.Date(2026, 10, 24, 12, 0, 0, 0, london)
	one, _ := s.Next(before, london)
	two, _ := s.Next(one, london)
	three, _ := s.Next(two, london)
	if one.Day() != 25 || two.Day() != 26 || three.Day() != 27 {
		t.Fatalf("fired at %s, %s, %s", one, two, three)
	}
	// 09:00 in New York is a different instant from 09:00 in London.
	nine, _ := ParseCron("0 9 * * *")
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	ny, _ := nine.Next(now, zone(t, "America/New_York"))
	ldn, _ := nine.Next(now, london)
	if ny.Sub(ldn) != 5*time.Hour {
		t.Fatalf("New York %s, London %s", ny, ldn)
	}
}

func TestTriggersNeedOneWayOfSayingWhen(t *testing.T) {
	good := []Trigger{
		{ID: "a", Type: TriggerTimer, Every: "1h"},
		{ID: "b", Type: TriggerTimer, Cron: "0 9 * * MON-FRI"},
		{ID: "c", Type: TriggerTimer, Cron: "0 9 * * *", Zone: "UTC"},
	}
	if err := checkTriggers(good); err != nil {
		t.Fatal(err)
	}
	for name, tr := range map[string]Trigger{
		"both":             {ID: "t", Type: TriggerTimer, Every: "1h", Cron: "0 9 * * *"},
		"neither":          {ID: "t", Type: TriggerTimer},
		"zone with every":  {ID: "t", Type: TriggerTimer, Every: "1h", Zone: "UTC"},
		"unknown zone":     {ID: "t", Type: TriggerTimer, Cron: "0 9 * * *", Zone: "Mars/Olympus"},
		"bad cron":         {ID: "t", Type: TriggerTimer, Cron: "99 9 * * *"},
		"no such day":      {ID: "t", Type: TriggerTimer, Cron: "0 0 31 2 *"},
		"a long cron":      {ID: "t", Type: TriggerTimer, Cron: "0 9 * * *" + string(make([]byte, 200))},
		"every too often":  {ID: "t", Type: TriggerTimer, Every: "10s"},
		"every not a time": {ID: "t", Type: TriggerTimer, Every: "often"},
	} {
		if err := checkTriggers([]Trigger{tr}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestTriggerNextFollowsItsKind(t *testing.T) {
	from := time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC)
	if got := (Trigger{Every: "2h"}).Next(from); !got.Equal(from.Add(2 * time.Hour)) {
		t.Fatalf("every = %s", got)
	}
	got := (Trigger{Cron: "0 12 * * *", Zone: "UTC"}).Next(from)
	if !got.Equal(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("cron = %s", got)
	}
}

// Some places change their clocks at midnight, so one day has no 00:00. The
// search for the next time must get past that day.
func TestCronGetsPastADayWithNoMidnight(t *testing.T) {
	for _, c := range []struct {
		zone       string
		year, m, d int
	}{{"America/Havana", 2027, 3, 14}, {"Atlantic/Azores", 2027, 3, 28}, {"Asia/Beirut", 2027, 3, 28}} {
		loc := zone(t, c.zone)
		s, err := ParseCron("30 9 * * *")
		if err != nil {
			t.Fatal(err)
		}
		at := time.Date(c.year, time.Month(c.m), c.d-2, 12, 0, 0, 0, loc)
		found := make(chan []time.Time, 1)
		go func() {
			var out []time.Time
			for range 3 {
				at, _ = s.Next(at, loc)
				out = append(out, at)
			}
			found <- out
		}()
		select {
		case got := <-found:
			for i, g := range got {
				if want := time.Date(c.year, time.Month(c.m), c.d-1+i, 9, 30, 0, 0, loc); !g.Equal(want) {
					t.Errorf("%s: %s, want %s", c.zone, g, want)
				}
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the search never ends", c.zone)
		}
	}
}
