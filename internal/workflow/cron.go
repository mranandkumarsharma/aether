package workflow

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed five-field cron expression: minute, hour, day of the
// month, month, and day of the week. Each field takes `*`, a number, a range
// `a-b`, a step `*/n` or `a-b/n`, or a comma list of those. Months and days of
// the week may be written as names (JAN, MON). Sunday is 0 or 7.
//
// As in cron, a time matches when its minute, hour, and month match and either
// the day of the month or the day of the week does, unless one of those two
// fields is `*`, and then the other alone decides.
type Schedule struct {
	minute, hour, dom, month, dow uint64
	domStar, dowStar              bool
}

// searchYears is how far ahead a schedule is searched. An expression with no
// time in that span, such as 30 February, is refused.
const searchYears = 5

var monthNames = []string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}
var dayNames = []string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}

// ParseCron reads a cron expression.
func ParseCron(expr string) (Schedule, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return Schedule{}, fmt.Errorf("a schedule has 5 fields (minute hour day month weekday), such as 0 9 * * MON-FRI")
	}
	var s Schedule
	var err error
	spec := []struct {
		name     string
		text     string
		min, max int
		names    []string
		base     int
		out      *uint64
	}{
		{"minute", fields[0], 0, 59, nil, 0, &s.minute},
		{"hour", fields[1], 0, 23, nil, 0, &s.hour},
		{"day of the month", fields[2], 1, 31, nil, 0, &s.dom},
		{"month", fields[3], 1, 12, monthNames, 1, &s.month},
		{"day of the week", fields[4], 0, 7, dayNames, 0, &s.dow},
	}
	for _, f := range spec {
		if *f.out, err = parseField(f.text, f.min, f.max, f.names, f.base); err != nil {
			return Schedule{}, fmt.Errorf("%s %q: %w", f.name, f.text, err)
		}
	}
	// 7 is another way to write Sunday.
	if s.dow&(1<<7) != 0 {
		s.dow = s.dow&^(1<<7) | 1
	}
	s.domStar, s.dowStar = strings.HasPrefix(fields[2], "*"), strings.HasPrefix(fields[4], "*")
	return s, nil
}

func parseField(text string, min, max int, names []string, base int) (uint64, error) {
	number := func(s string) (int, error) {
		for i, n := range names {
			if strings.EqualFold(s, n) {
				return i + base, nil
			}
		}
		v, err := strconv.Atoi(s)
		if err != nil || v < min || v > max {
			return 0, fmt.Errorf("%q is not from %d to %d", s, min, max)
		}
		return v, nil
	}
	var set uint64
	for _, part := range strings.Split(text, ",") {
		span, stepText, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			var err error
			if step, err = strconv.Atoi(stepText); err != nil || step < 1 {
				return 0, fmt.Errorf("a step must be a whole number above 0")
			}
		}
		lo, hi := min, max
		switch {
		case span == "*":
		case strings.Contains(span, "-"):
			from, to, _ := strings.Cut(span, "-")
			var err error
			if lo, err = number(from); err != nil {
				return 0, err
			}
			if hi, err = number(to); err != nil {
				return 0, err
			}
			if lo > hi {
				return 0, fmt.Errorf("the range %q runs backwards", span)
			}
		default:
			var err error
			if lo, err = number(span); err != nil {
				return 0, err
			}
			if !stepped {
				hi = lo
			}
		}
		for v := lo; v <= hi; v += step {
			set |= 1 << uint(v)
		}
	}
	return set, nil
}

func (s Schedule) day(t time.Time) bool {
	if s.month&(1<<uint(t.Month())) == 0 {
		return false
	}
	dom := s.dom&(1<<uint(t.Day())) != 0
	dow := s.dow&(1<<uint(t.Weekday())) != 0
	switch {
	case s.domStar || s.dowStar:
		return dom && dow
	default:
		return dom || dow
	}
}

// Next returns the first time after the given one that the schedule names, by
// the clock of loc. A time that a change of clocks skips is skipped, and one it
// repeats comes once. It reports false if there is none in the next five years.
func (s Schedule) Next(after time.Time, loc *time.Location) (time.Time, bool) {
	after = after.In(loc)
	// Days are counted at noon: where the clocks change at midnight, a day has
	// no 00:00, and stepping from midnight to midnight never gets past it.
	noon := func(n int) time.Time {
		return time.Date(after.Year(), after.Month(), after.Day()+n, 12, 0, 0, 0, loc)
	}
	end := noon(0).AddDate(searchYears, 0, 0)
	for n := 0; noon(n).Before(end); n++ {
		day := noon(n)
		if !s.day(day) {
			continue
		}
		for h := 0; h < 24; h++ {
			if s.hour&(1<<uint(h)) == 0 {
				continue
			}
			for m := 0; m < 60; m++ {
				if s.minute&(1<<uint(m)) == 0 {
					continue
				}
				at := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc)
				// A time inside a skipped hour is moved on by the clock; it is not
				// one the schedule named.
				if at.Hour() != h || at.Minute() != m || !at.After(after) {
					continue
				}
				return at, true
			}
		}
	}
	return time.Time{}, false
}
