package mac

// The scripts. Each reads what it was given from argv and nothing else.

// mkdate builds a date from numbers, whatever the Mac's language.
var mkdate = []string{
	"on mkdate(y, m, d, hh, mm)",
	"set t to current date",
	"set day of t to 1",
	"set year of t to (y as integer)",
	"set month of t to (m as integer)",
	"set day of t to (d as integer)",
	"set hours of t to (hh as integer)",
	"set minutes of t to (mm as integer)",
	"set seconds of t to 0",
	"return t",
	"end mkdate",
}

// fmtdate writes a date as 2026-12-22 09:00.
var fmtdate = []string{
	"on pad(n)",
	"return text -2 thru -1 of (\"0\" & (n as integer))",
	"end pad",
	"on fmtdate(t)",
	"return ((year of t) as text) & \"-\" & pad(month of t as integer) & \"-\" & pad(day of t) & \" \" & pad(hours of t) & \":\" & pad(minutes of t)",
	"end fmtdate",
}

func with(handlers []string, body ...string) []string {
	return append(append([]string{}, handlers...), body...)
}

// addReminder: title, notes, list, has due (1 or 0), then the due date's parts.
var addReminder = with(mkdate,
	"on run argv",
	"tell application \"Reminders\"",
	"if (item 3 of argv) is \"\" then",
	"set l to default list",
	"else",
	"set l to list (item 3 of argv)",
	"end if",
	"set r to make new reminder at end of reminders of l with properties {name:(item 1 of argv), body:(item 2 of argv)}",
	"if (item 4 of argv) is \"1\" then set due date of r to my mkdate(item 5 of argv, item 6 of argv, item 7 of argv, item 8 of argv, item 9 of argv)",
	"end tell",
	"return \"ok\"",
	"end run")

// listReminders: a list's name, or empty for every list. One line each:
// list, title, due date if any.
var listReminders = with(fmtdate,
	"on run argv",
	"set out to {}",
	"tell application \"Reminders\"",
	"if (item 1 of argv) is \"\" then",
	"set ls to every list",
	"else",
	"set ls to {list (item 1 of argv)}",
	"end if",
	"repeat with l in ls",
	"repeat with r in (every reminder of l whose completed is false)",
	"set line_ to (name of l) & \": \" & (name of r)",
	"set d to due date of r",
	"if d is not missing value then set line_ to line_ & \" (due \" & my fmtdate(d) & \")\"",
	"set end of out to line_",
	"end repeat",
	"end repeat",
	"end tell",
	"set AppleScript's text item delimiters to linefeed",
	"return out as text",
	"end run")

// addEvent: title, notes, calendar, then the start's and end's parts.
var addEvent = with(mkdate,
	"on run argv",
	"set s to mkdate(item 4 of argv, item 5 of argv, item 6 of argv, item 7 of argv, item 8 of argv)",
	"set e to mkdate(item 9 of argv, item 10 of argv, item 11 of argv, item 12 of argv, item 13 of argv)",
	"tell application \"Calendar\"",
	"if (item 3 of argv) is \"\" then",
	"set c to first calendar whose writable is true",
	"else",
	"set c to calendar (item 3 of argv)",
	"end if",
	"make new event at end of events of c with properties {summary:(item 1 of argv), description:(item 2 of argv), start date:s, end date:e}",
	"end tell",
	"return \"ok\"",
	"end run")

// listEvents: a number of days from today. One line each: start, end time,
// title, calendar; the tool sorts them. Events that repeat show only
// when an occurrence of theirs is stored in that range.
var listEvents = with(append(append([]string{}, mkdate...), fmtdate...),
	"on run argv",
	"set t to current date",
	"set s to mkdate(year of t, month of t as integer, day of t, 0, 0)",
	"set e to s + (item 1 of argv as integer) * days",
	"set out to {}",
	"tell application \"Calendar\"",
	"repeat with c in calendars",
	"repeat with ev in (every event of c whose start date ≥ s and start date < e)",
	"set end of out to my fmtdate(start date of ev) & \"–\" & text -5 thru -1 of my fmtdate(end date of ev) & \"  \" & (summary of ev) & \" (\" & (name of c) & \")\"",
	"end repeat",
	"end repeat",
	"end tell",
	"set AppleScript's text item delimiters to linefeed",
	"return out as text",
	"end run")

// addNote: the note's HTML, then a folder's name or empty.
var addNote = []string{
	"on run argv",
	"tell application \"Notes\"",
	"if (item 2 of argv) is \"\" then",
	"make new note with properties {body:(item 1 of argv)}",
	"else",
	"make new note at folder (item 2 of argv) with properties {body:(item 1 of argv)}",
	"end if",
	"end tell",
	"return \"ok\"",
	"end run",
}

// draftMail: subject, body, addresses one per line. The message is shown,
// never sent.
var draftMail = []string{
	"on run argv",
	"tell application \"Mail\"",
	"set m to make new outgoing message with properties {subject:(item 1 of argv), content:(item 2 of argv), visible:true}",
	"tell m",
	"repeat with a in paragraphs of (item 3 of argv)",
	"make new to recipient at end of to recipients with properties {address:(a as text)}",
	"end repeat",
	"end tell",
	"activate",
	"end tell",
	"return \"ok\"",
	"end run",
}
