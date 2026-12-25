package mac

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

// event is one event of the Calendar app, as findEvent printed it.
type event struct {
	id, calendar, title string
	start, end          time.Time
	repeats, allDay     bool
	// raw is what findEvent printed: an approval holds its hash, so a change
	// to the event after it was approved stops the call.
	raw string
}

func (ev event) describe() string {
	return strconv.Quote(ev.title) + " (" + ev.calendar + "), " + span(ev.start, ev.end)
}

func span(s, e time.Time) string {
	if s.Format("2006-01-02") == e.Format("2006-01-02") {
		return s.Format("Mon 2 Jan 15:04") + "–" + e.Format("15:04")
	}
	return s.Format("Mon 2 Jan 15:04") + " to " + e.Format("Mon 2 Jan 15:04")
}

const minute = "2006-01-02 15:04"

// findOne looks an event up by its id.
func findOne(ctx context.Context, run Run, id string) (event, error) {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 300 || strings.ContainsAny(id, "\n\r") {
		return event{}, errors.New("give the event's id, from calendar_list")
	}
	out, err := osascript(ctx, run, findEvent, id)
	if err != nil {
		return event{}, err
	}
	f := strings.Split(out, "\x1f")
	if strings.TrimSpace(out) == "" || len(f) != 6 {
		return event{}, fmt.Errorf("no event with the id %s", id)
	}
	ev := event{id: id, calendar: oneLine(f[0]), title: oneLine(f[1]), repeats: f[4] == "1", allDay: f[5] == "1", raw: out}
	loc := time.Now().Location()
	if ev.start, err = time.ParseInLocation(minute, f[2], loc); err != nil {
		return event{}, fmt.Errorf("the event's start %q: %w", f[2], err)
	}
	if ev.end, err = time.ParseInLocation(minute, f[3], loc); err != nil {
		return event{}, fmt.Errorf("the event's end %q: %w", f[3], err)
	}
	if ev.repeats {
		return event{}, errors.New("the event repeats; Aether does not change repeating events yet, so change it in Calendar")
	}
	return ev, nil
}

// eventTool changes one event. Each call asks first: what it shows is read
// from the event as it is, and the call stops if the event has changed since.
func eventTool(run Run, name, about string, params []toolkit.Param, summary func(event, toolkit.Args) (string, error),
	do func(context.Context, event, toolkit.Args) (string, error)) toolkit.Tool {
	return toolkit.Tool{
		Name: name, Version: "1", Description: about, Params: params, Timeout: timeout, MaxOutput: 4000,
		Preview: func(_ agent.Agent, args toolkit.Args) (string, string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			ev, err := findOne(ctx, run, str(args, "id"))
			if err != nil {
				return "", "", err
			}
			s, err := summary(ev, args)
			return s, asShown(ev, s), err
		},
		Run: func(ctx context.Context, _ agent.Agent, args toolkit.Args, c execution.Call) (string, error) {
			ev, err := findOne(ctx, run, str(args, "id"))
			if err != nil {
				return "", err
			}
			// What was approved is the event as it was, and what is made of it:
			// "tomorrow" is another day after midnight.
			s, err := summary(ev, args)
			if err != nil {
				return "", err
			}
			if asShown(ev, s) != c.Precondition {
				return "", errors.New("the event, or the day, has changed since it was approved; ask again")
			}
			return do(ctx, ev, args)
		},
	}
}

func asShown(ev event, summary string) string {
	return toolkit.Hash([]byte(ev.raw + "\x00" + summary))
}

// edit is what calendar_update makes of an event.
type edit struct {
	title, notes string
	notesGiven   bool
	start, end   time.Time
}

func changed(ev event, args toolkit.Args, now time.Time) (edit, error) {
	ch := edit{title: ev.title, start: ev.start, end: ev.end}
	title, err := toolkit.Words(args, "title", maxTitle, false)
	if err != nil {
		return ch, err
	}
	if title != "" {
		ch.title = title
	}
	if _, ok := args["notes"]; ok {
		if ch.notes, err = toolkit.Words(args, "notes", maxText, false); err != nil {
			return ch, err
		}
		ch.notesGiven = true
	}
	start, hasStart, err := when(str(args, "start"), now)
	if err != nil {
		return ch, err
	}
	end, hasEnd, err := when(str(args, "end"), now)
	if err != nil {
		return ch, err
	}
	if (hasStart || hasEnd) && ev.allDay {
		return ch, errors.New("the event lasts all day; change its days in Calendar")
	}
	if hasStart {
		ch.start, ch.end = start, start.Add(ev.end.Sub(ev.start))
	}
	if hasEnd {
		ch.end = end
	}
	if !ch.end.After(ch.start) {
		return ch, errors.New("the end must be after the start")
	}
	if title == "" && !ch.notesGiven && !hasStart && !hasEnd {
		return ch, errors.New("give a new title, start, end or notes")
	}
	return ch, nil
}

// clockOn is a time of day on d's day: 9:00 or 17:30, or def if s is empty.
func clockOn(d time.Time, s, def string) (time.Time, error) {
	if s = strings.TrimSpace(s); s == "" {
		s = def
	}
	c, err := time.Parse("15:04", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q: write the time as 9:00 or 17:30", s)
	}
	return time.Date(d.Year(), d.Month(), d.Day(), c.Hour(), c.Minute(), 0, 0, d.Location()), nil
}

// freeTime gives the gaps of at least least between from and to that no event
// covers. Events that last all day do not count as busy.
func freeTime(out string, from, to time.Time, least time.Duration) (string, error) {
	type busy struct{ s, e time.Time }
	var bs []busy
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(strings.TrimSpace(rec), "\x1f")
		if len(f) != 3 || f[2] == "1" {
			continue
		}
		s, err1 := time.ParseInLocation(minute, f[0], from.Location())
		e, err2 := time.ParseInLocation(minute, f[1], from.Location())
		if err1 != nil || err2 != nil {
			return "", fmt.Errorf("an event's times %q and %q could not be read", f[0], f[1])
		}
		bs = append(bs, busy{s, e})
	}
	sort.Slice(bs, func(i, j int) bool { return bs[i].s.Before(bs[j].s) })
	var free []string
	at := from
	add := func(until time.Time) {
		if until.After(to) {
			until = to
		}
		if until.Sub(at) >= least {
			free = append(free, at.Format("15:04")+"–"+until.Format("15:04")+" ("+length(until.Sub(at))+")")
		}
	}
	for _, b := range bs {
		if b.s.After(at) {
			add(b.s)
		}
		if b.e.After(at) {
			at = b.e
		}
		if !at.Before(to) {
			break
		}
	}
	if at.Before(to) {
		add(to)
	}
	day := from.Format("Mon 2 Jan")
	if len(free) == 0 {
		return fmt.Sprintf("No free time of %s on %s between %s and %s.", length(least), day, from.Format("15:04"), to.Format("15:04")), nil
	}
	return "Free on " + day + ": " + strings.Join(free, ", ") + ".", nil
}

func length(d time.Duration) string {
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h == 0:
		return strconv.Itoa(m) + " min"
	case m == 0:
		return strconv.Itoa(h) + " h"
	}
	return strconv.Itoa(h) + " h " + strconv.Itoa(m) + " min"
}
