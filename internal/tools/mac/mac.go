// Package mac has tools for the everyday apps of the Mac: Reminders, Calendar,
// Notes, Mail, the clipboard, opening links, and speech. Mail only drafts and
// sends here; tools/mail reads it, since the Mail app takes minutes to search a
// large inbox.
//
// Scripts are fixed. What a tool is given (a title, a date, a note) reaches a
// script only as its arguments, so nothing it says can become part of the
// script. A tool that adds or changes something asks first; reading reminders
// or the calendar, copying, and speaking do not. The first use of each app
// makes macOS ask once whether Aether may control it.
package mac

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

// Names of the tools. Only admins' agents may have them: they act on this
// Mac's own apps.
var Names = []string{"reminders_add", "reminders_list", "calendar_add", "calendar_list", "calendar_update",
	"calendar_delete", "calendar_free", "notes_add", "mail_draft",
	"mail_send", "clipboard_copy", "open_link", "speak"}

// Run runs a program with arguments and returns what it printed. It is a
// parameter so that tests run nothing.
type Run func(ctx context.Context, program string, args ...string) (string, error)

// System runs a program of the Mac.
func System(ctx context.Context, program string, args ...string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("this tool works on macOS only")
	}
	out, err := exec.CommandContext(ctx, program, args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if strings.Contains(text, "-1743") || strings.Contains(text, "Not authorized") {
			return "", errors.New("macOS has not let Aether control this app: allow it in System Settings, Privacy & Security, Automation")
		}
		if strings.Contains(text, "-1712") {
			return "", errors.New(busy)
		}
		return "", fmt.Errorf("%v: %s", err, text)
	}
	return text, nil
}

// osascript runs a script with its arguments after "--", so that text
// beginning with "-" is still text.
func osascript(ctx context.Context, run Run, lines []string, args ...string) (string, error) {
	argv := make([]string, 0, 2*len(lines)+1+len(args))
	for _, line := range lines {
		argv = append(argv, "-e", line)
	}
	return run(ctx, "/usr/bin/osascript", append(append(argv, "--"), args...)...)
}

// busy is what a timed-out request to an app says: the app did not answer,
// and why that usually is.
const busy = "the app did not answer in time: it may be busy, such as Mail still downloading messages " +
	"(see Window, Activity), or showing a dialog that waits for a click. Try again once it is free"

const (
	maxText  = 4000
	maxTitle = 200
	timeout  = 30 * time.Second
)

// Tools returns the tools, which run programs with run.
func Tools(run Run) []toolkit.Tool { return tools(run, time.Now) }

func tools(run Run, now func() time.Time) []toolkit.Tool {
	return []toolkit.Tool{
		change("reminders_add", "Add a reminder to the Reminders app, with an optional due date and list.",
			[]toolkit.Param{
				{Name: "title", Kind: "string", Required: true, Description: "What to be reminded of."},
				{Name: "due", Kind: "string", Description: "When, such as 2026-12-22 09:00, tomorrow 9:00, or today 17:30. None if omitted."},
				{Name: "notes", Kind: "string", Description: "More detail."},
				{Name: "list", Kind: "string", Description: "The list, such as Groceries. The default list if omitted."},
			},
			func(args toolkit.Args) (string, error) {
				s := "Add a reminder: " + str(args, "title")
				due, has, err := when(str(args, "due"), now())
				if err != nil {
					return "", err
				}
				if has {
					s += ", due " + due.Format(shown)
				}
				if l := str(args, "list"); l != "" {
					s += ", in the list " + l
				}
				if n := str(args, "notes"); n != "" {
					s += "\nnotes: " + n
				}
				return s, nil
			},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				title, err := toolkit.Words(args, "title", maxTitle, true)
				if err != nil {
					return "", err
				}
				notes, err := toolkit.Words(args, "notes", maxText, false)
				if err != nil {
					return "", err
				}
				due, has, err := when(str(args, "due"), now())
				if err != nil {
					return "", err
				}
				if _, err := osascript(ctx, run, addReminder, append([]string{title, notes, str(args, "list"), flag(has)}, parts(due)...)...); err != nil {
					return "", err
				}
				return "Added the reminder " + strconv.Quote(title) + ".", nil
			}),
		read("reminders_list", "List reminders not yet done, from one list or all of them, with their due dates.",
			[]toolkit.Param{{Name: "list", Kind: "string", Description: "Only this list. All lists if omitted."}},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				out, err := osascript(ctx, run, listReminders, str(args, "list"))
				if err != nil {
					return "", err
				}
				if out == "" {
					return "No reminders to do.", nil
				}
				return out, nil
			}),
		change("calendar_add", "Add an event to the Calendar app.",
			[]toolkit.Param{
				{Name: "title", Kind: "string", Required: true, Description: "What the event is."},
				{Name: "start", Kind: "string", Required: true, Description: "When it starts, such as 2026-12-22 14:00 or tomorrow 9:00."},
				{Name: "end", Kind: "string", Description: "When it ends. An hour after the start if omitted."},
				{Name: "notes", Kind: "string", Description: "More detail."},
				{Name: "calendar", Kind: "string", Description: "Which calendar. The first one that can be changed if omitted."},
			},
			func(args toolkit.Args) (string, error) {
				start, end, err := times(args, now())
				if err != nil {
					return "", err
				}
				s := "Add a calendar event: " + str(args, "title") + ", from " + start.Format(shown) + " to " + end.Format(shown)
				if c := str(args, "calendar"); c != "" {
					s += ", in the calendar " + c
				}
				if n := str(args, "notes"); n != "" {
					s += "\nnotes: " + n
				}
				return s, nil
			},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				title, err := toolkit.Words(args, "title", maxTitle, true)
				if err != nil {
					return "", err
				}
				notes, err := toolkit.Words(args, "notes", maxText, false)
				if err != nil {
					return "", err
				}
				start, end, err := times(args, now())
				if err != nil {
					return "", err
				}
				args2 := append([]string{title, notes, str(args, "calendar")}, parts(start)...)
				if _, err := osascript(ctx, run, addEvent, append(args2, parts(end)...)...); err != nil {
					return "", err
				}
				return "Added " + strconv.Quote(title) + " on " + start.Format("Mon 2 Jan 15:04") + ".", nil
			}),
		// An event may be an invitation someone else sent.
		fromOutside(read("calendar_list", "List the calendar's events from today on, for a number of days, such as for a morning brief.",
			[]toolkit.Param{{Name: "days", Kind: "integer", Description: "How many days, from 1 (today) to 31. 1 if omitted."}},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				days, err := toolkit.Whole(args, "days", 1, 1, 31)
				if err != nil {
					return "", err
				}
				out, err := osascript(ctx, run, listEvents, strconv.Itoa(days))
				if err != nil {
					return "", err
				}
				// Each line starts with its date and time, so this is by time.
				lines := strings.Split(out, "\n")
				sort.Strings(lines)
				out = strings.TrimSpace(strings.Join(lines, "\n"))
				if out == "" {
					return "Nothing on the calendar.", nil
				}
				return out, nil
			})),
		eventTool(run, "calendar_update", "Change an event in the Calendar app: its title, times or notes. Give the id calendar_list shows; what is not given stays.",
			[]toolkit.Param{
				{Name: "id", Kind: "string", Required: true, Description: "The event's id, from calendar_list."},
				{Name: "title", Kind: "string", Description: "A new title."},
				{Name: "start", Kind: "string", Description: "A new start, such as 2026-12-22 14:00. The event keeps its length if no end is given."},
				{Name: "end", Kind: "string", Description: "A new end."},
				{Name: "notes", Kind: "string", Description: "New notes, in place of the old."},
			},
			func(ev event, args toolkit.Args) (string, error) {
				ch, err := changed(ev, args, now())
				if err != nil {
					return "", err
				}
				s := "Change the event " + ev.describe() + ":"
				if ch.title != ev.title {
					s += "\ntitle: " + ch.title
				}
				if !ch.start.Equal(ev.start) || !ch.end.Equal(ev.end) {
					s += "\ntime: " + span(ch.start, ch.end)
				}
				if ch.notesGiven {
					s += "\nnotes: " + ch.notes
				}
				return s, nil
			},
			func(ctx context.Context, ev event, args toolkit.Args) (string, error) {
				ch, err := changed(ev, args, now())
				if err != nil {
					return "", err
				}
				keep := flag(!ch.notesGiven)
				argv := append([]string{ev.id, ch.title, ch.notes, keep}, parts(ch.start)...)
				out, err := osascript(ctx, run, updateEvent, append(argv, parts(ch.end)...)...)
				if err != nil {
					return "", err
				}
				if out != "ok" {
					return "", errors.New("the event is gone")
				}
				return "Changed the event to " + strconv.Quote(ch.title) + ", " + span(ch.start, ch.end) + ".", nil
			}),
		eventTool(run, "calendar_delete", "Delete an event from the Calendar app. Give the id calendar_list shows.",
			[]toolkit.Param{{Name: "id", Kind: "string", Required: true, Description: "The event's id, from calendar_list."}},
			func(ev event, _ toolkit.Args) (string, error) {
				return "Delete the event " + ev.describe() + ".", nil
			},
			func(ctx context.Context, ev event, _ toolkit.Args) (string, error) {
				out, err := osascript(ctx, run, deleteEvent, ev.id)
				if err != nil {
					return "", err
				}
				if out != "ok" {
					return "", errors.New("the event is gone")
				}
				return "Deleted the event " + ev.describe() + ".", nil
			}),
		read("calendar_free", "Find free time on one day of the calendar, between two times, such as to suggest a meeting.",
			[]toolkit.Param{
				{Name: "day", Kind: "string", Description: "The day, such as 2026-12-22, today or tomorrow. Today if omitted."},
				{Name: "from", Kind: "string", Description: "The earliest time, such as 9:00. 9:00 if omitted."},
				{Name: "to", Kind: "string", Description: "The latest time, such as 18:00. 18:00 if omitted."},
				{Name: "minutes", Kind: "integer", Description: "The shortest free time worth giving, from 5 to 480 minutes. 30 if omitted."},
			},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				day := str(args, "day")
				if day == "" {
					day = "today"
				}
				d, _, err := when(day, now())
				if err != nil {
					return "", err
				}
				from, err := clockOn(d, str(args, "from"), "9:00")
				if err != nil {
					return "", err
				}
				to, err := clockOn(d, str(args, "to"), "18:00")
				if err != nil {
					return "", err
				}
				if !to.After(from) {
					return "", errors.New("to must be after from")
				}
				minutes, err := toolkit.Whole(args, "minutes", 30, 5, 480)
				if err != nil {
					return "", err
				}
				out, err := osascript(ctx, run, dayEvents, strconv.Itoa(d.Year()), strconv.Itoa(int(d.Month())), strconv.Itoa(d.Day()))
				if err != nil {
					return "", err
				}
				return freeTime(out, from, to, time.Duration(minutes)*time.Minute)
			}),
		change("notes_add", "Make a note in the Notes app.",
			[]toolkit.Param{
				{Name: "title", Kind: "string", Required: true, Description: "The note's title."},
				{Name: "body", Kind: "string", Required: true, Description: "What the note says."},
				{Name: "folder", Kind: "string", Description: "The folder, such as Notes. The default folder if omitted."},
			},
			func(args toolkit.Args) (string, error) {
				s := "Make a note: " + str(args, "title")
				if f := str(args, "folder"); f != "" {
					s += ", in the folder " + f
				}
				return s + "\n\n" + str(args, "body"), nil
			},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				title, err := toolkit.Words(args, "title", maxTitle, true)
				if err != nil {
					return "", err
				}
				body, err := toolkit.Words(args, "body", maxText, true)
				if err != nil {
					return "", err
				}
				// Notes keeps HTML; the text is escaped, so it is shown as written.
				page := "<div><h1>" + html.EscapeString(title) + "</h1></div><div>" +
					strings.ReplaceAll(html.EscapeString(body), "\n", "<br>") + "</div>"
				if _, err := osascript(ctx, run, addNote, page, str(args, "folder")); err != nil {
					return "", err
				}
				return "Made the note " + strconv.Quote(title) + ".", nil
			}),
		change("mail_draft", "Open a new email in Mail, ready for you to read and send. It is not sent.",
			[]toolkit.Param{
				{Name: "to", Kind: "string", Required: true, Description: "Addresses, separated by commas."},
				{Name: "subject", Kind: "string", Required: true, Description: "The subject."},
				{Name: "body", Kind: "string", Required: true, Description: "The message."},
			},
			func(args toolkit.Args) (string, error) {
				return "Open an email draft to " + str(args, "to") + ": " + str(args, "subject") + "\n\n" + str(args, "body"), nil
			},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				to, err := addresses(str(args, "to"), true)
				if err != nil {
					return "", err
				}
				subject, err := toolkit.Words(args, "subject", maxTitle, true)
				if err != nil {
					return "", err
				}
				body, err := toolkit.Words(args, "body", maxText, true)
				if err != nil {
					return "", err
				}
				if _, err := osascript(ctx, run, draftMail, subject, body, strings.Join(to, "\n")); err != nil {
					return "", err
				}
				return "Opened a draft to " + strings.Join(to, ", ") + " in Mail. It is not sent.", nil
			}),
		change("mail_send", "Send an email from Mail. The person approves the exact message first; once sent it cannot be taken back.",
			[]toolkit.Param{
				{Name: "to", Kind: "string", Required: true, Description: "Addresses, separated by commas."},
				{Name: "cc", Kind: "string", Description: "Addresses to copy, separated by commas."},
				{Name: "subject", Kind: "string", Required: true, Description: "The subject."},
				{Name: "body", Kind: "string", Required: true, Description: "The message."},
			},
			func(args toolkit.Args) (string, error) {
				m, err := outgoing(args)
				if err != nil {
					return "", err
				}
				s := "Send an email. Once sent it cannot be taken back.\nTo: " + strings.Join(m.to, ", ")
				if len(m.cc) > 0 {
					s += "\nCc: " + strings.Join(m.cc, ", ")
				}
				return s + "\nSubject: " + m.subject + "\n\n" + m.body, nil
			},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				m, err := outgoing(args)
				if err != nil {
					return "", err
				}
				out, err := osascript(ctx, run, sendMail, m.subject, m.body, strings.Join(m.to, "\n"), strings.Join(m.cc, "\n"))
				if err != nil {
					return "", err
				}
				if out != "ok" {
					return "", errors.New("mail did not send the message: is an account set up in Mail?")
				}
				return "Sent " + strconv.Quote(m.subject) + " to " + strings.Join(append(m.to, m.cc...), ", ") + ".", nil
			}),
		read("clipboard_copy", "Put text on the clipboard, ready to paste.",
			[]toolkit.Param{{Name: "text", Kind: "string", Required: true, Description: "The text."}},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				t, err := toolkit.Words(args, "text", 100_000, true)
				if err != nil {
					return "", err
				}
				if _, err := osascript(ctx, run, []string{"on run argv", "set the clipboard to (item 1 of argv)", "end run"}, t); err != nil {
					return "", err
				}
				return "Copied.", nil
			}),
		change("open_link", "Open a web address in the browser, or an app by name.",
			[]toolkit.Param{
				{Name: "url", Kind: "string", Description: "An http or https address."},
				{Name: "app", Kind: "string", Description: "An app's name, such as Music."},
			},
			func(args toolkit.Args) (string, error) {
				if u := str(args, "url"); u != "" {
					return "Open " + u, nil
				}
				return "Open the app " + str(args, "app"), nil
			},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				link, app := str(args, "url"), strings.TrimSpace(str(args, "app"))
				switch {
				case link != "" && app != "", link == "" && app == "":
					return "", errors.New("give either url or app")
				case link != "":
					u, err := url.Parse(link)
					if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
						return "", errors.New("url must be an http or https address")
					}
					_, err = run(ctx, "/usr/bin/open", "--", u.String())
					return "Opened " + u.String() + ".", err
				default:
					if strings.ContainsAny(app, "/\n") || len(app) > 100 {
						return "", errors.New("app must be an app's name, such as Music")
					}
					_, err := run(ctx, "/usr/bin/open", "-a", app)
					return "Opened " + app + ".", err
				}
			}),
		read("speak", "Say text aloud on the Mac.",
			[]toolkit.Param{{Name: "text", Kind: "string", Required: true, Description: "What to say, up to 1000 characters."}},
			func(ctx context.Context, args toolkit.Args) (string, error) {
				t, err := toolkit.Words(args, "text", 1000, true)
				if err != nil {
					return "", err
				}
				_, err = run(ctx, "/usr/bin/say", "--", t)
				return "Said it.", err
			}),
	}
}

// change is a tool that adds or changes something: each call asks first.
func change(name, about string, params []toolkit.Param, summary func(toolkit.Args) (string, error),
	do func(context.Context, toolkit.Args) (string, error)) toolkit.Tool {
	return toolkit.Tool{
		Name: name, Version: "1", Description: about, Params: params, Timeout: timeout, MaxOutput: 4000,
		Preview: func(_ agent.Agent, args toolkit.Args) (string, string, error) {
			// The precondition is what was shown: an approval is for exactly that.
			s, err := summary(args)
			return s, toolkit.Hash([]byte(s)), err
		},
		Run: func(ctx context.Context, _ agent.Agent, args toolkit.Args, c execution.Call) (string, error) {
			// "tomorrow" approved before midnight is another day after it.
			if s, err := summary(args); err != nil {
				return "", err
			} else if c.Precondition != "" && toolkit.Hash([]byte(s)) != c.Precondition {
				return "", errors.New("the day has changed since this was approved; ask again")
			}
			return do(ctx, args)
		},
	}
}

// read is a tool that changes nothing of note, and may run without asking. It
// is quiet, but for the clipboard, which changes what a paste gives.
func read(name, about string, params []toolkit.Param, do func(context.Context, toolkit.Args) (string, error)) toolkit.Tool {
	return toolkit.Tool{
		Name: name, Version: "1", Description: about, Params: params, Timeout: timeout, MaxOutput: 16000, ReadOnly: true,
		Quiet: name != "clipboard_copy",
		Run: func(ctx context.Context, _ agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
			return do(ctx, args)
		},
	}
}

// fromOutside marks a tool whose answer others may have written.
func fromOutside(t toolkit.Tool) toolkit.Tool {
	t.Outside = true
	return t
}

// shown is how a time is written for a person to approve: the day itself,
// whatever word the agent used for it.
const shown = "Mon 2 Jan 2006 15:04"

// times are a new event's: an hour long unless an end is given.
func times(args toolkit.Args, now time.Time) (start, end time.Time, err error) {
	start, has, err := when(str(args, "start"), now)
	if err != nil || !has {
		return start, end, errors.New("start must be a date and time, such as 2026-12-22 14:00")
	}
	end, has, err = when(str(args, "end"), now)
	if err != nil {
		return start, end, err
	}
	if !has {
		end = start.Add(time.Hour)
	}
	if !end.After(start) {
		return start, end, errors.New("the end must be after the start")
	}
	return start, end, nil
}

func str(args toolkit.Args, name string) string {
	s, _ := args[name].(string)
	return s
}

// addresses reads email addresses separated by commas: from 1 to 20, or none
// if they are not required.
func addresses(s string, required bool) ([]string, error) {
	var out []string
	for _, a := range strings.Split(s, ",") {
		if a = strings.TrimSpace(a); a != "" {
			// Any line end inside one would make two addresses of it later.
			if !strings.Contains(a, "@") || strings.ContainsAny(a, "<>\"") || strings.ContainsFunc(a, func(r rune) bool {
				return unicode.IsSpace(r) || !unicode.IsPrint(r)
			}) {
				return nil, fmt.Errorf("%q is not an email address", a)
			}
			out = append(out, a)
		}
	}
	if len(out) > 20 || (required && len(out) == 0) {
		return nil, errors.New("give from 1 to 20 addresses")
	}
	return out, nil
}

type message struct {
	to, cc        []string
	subject, body string
}

// outgoing reads a message to send. What is approved and what is sent are
// read the same way, so they are the same.
func outgoing(args toolkit.Args) (message, error) {
	var m message
	var err error
	if m.to, err = addresses(str(args, "to"), true); err != nil {
		return m, err
	}
	if m.cc, err = addresses(str(args, "cc"), false); err != nil {
		return m, err
	}
	if len(m.to)+len(m.cc) > 20 {
		return m, errors.New("give at most 20 addresses in all")
	}
	if m.subject, err = toolkit.Words(args, "subject", maxTitle, true); err != nil {
		return m, err
	}
	m.body, err = toolkit.Words(args, "body", maxText, true)
	return m, err
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func flag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// parts are a time's year, month, day, hour and minute, as a script builds a
// date from them: the Mac's language never changes how they are read.
func parts(t time.Time) []string {
	return []string{strconv.Itoa(t.Year()), strconv.Itoa(int(t.Month())), strconv.Itoa(t.Day()), strconv.Itoa(t.Hour()), strconv.Itoa(t.Minute())}
}

// when reads a date and time in this Mac's zone: 2026-12-22 09:00, 2026-12-22
// (at 9:00), an RFC 3339 time, or today/tomorrow with a time. Empty is none.
func when(s string, now time.Time) (time.Time, bool, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return time.Time{}, false, nil
	}
	loc := now.Location()
	if t, err := time.Parse(time.RFC3339, strings.ToUpper(s)); err == nil {
		return t.In(loc), true, nil
	}
	for word, days := range map[string]int{"today": 0, "tomorrow": 1} {
		if rest, ok := strings.CutPrefix(s, word); ok {
			rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "at"))
			day := now.AddDate(0, 0, days)
			clock, err := time.Parse("15:04", strings.TrimSpace(rest))
			if rest == "" {
				clock, err = time.Parse("15:04", "09:00")
			}
			if err != nil {
				return time.Time{}, false, fmt.Errorf("%q: write the time as 9:00 or 17:30", s)
			}
			return time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, loc), true, nil
		}
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02t15:04", "2006-01-02 3:04pm", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			if layout == "2006-01-02" {
				t = t.Add(9 * time.Hour)
			}
			return t, true, nil
		}
	}
	return time.Time{}, false, fmt.Errorf("%q is not a date and time Aether reads, such as 2026-12-22 09:00 or tomorrow 9:00", s)
}
