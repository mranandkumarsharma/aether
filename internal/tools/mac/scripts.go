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
// title, calendar, and the event's id for calendar_update and
// calendar_delete; the tool sorts them. Events that repeat show only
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
	"set end of out to my fmtdate(start date of ev) & \"–\" & text -5 thru -1 of my fmtdate(end date of ev) & \"  \" & (summary of ev) & \" (\" & (name of c) & \") [id \" & (uid of ev) & \"]\"",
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

// newest gives the first and last place, in the inbox, of its newest n
// messages, whichever end of the inbox Mail keeps them at, and whether the
// first is the newest. Mail is never asked
// to search: on a large inbox a search by date takes minutes.
var newest = []string{
	"on newest(n)",
	"tell application \"Mail\"",
	"set total to count of messages of inbox",
	"if total is 0 then return {0, -1, true}",
	"if n > total then set n to total",
	"if total > 1 and (date received of message 1 of inbox) < (date received of message total of inbox) then",
	"return {total - n + 1, total, false}",
	"end if",
	"return {1, n, true}",
	"end tell",
	"end newest",
}

// keepMail says whether a message passes a list's filters: received since
// cutoff, unread if asked, and with the words in its sender and subject, any
// case. An empty word matches every message.
var keepMail = []string{
	"on keepMail(d, fromText, subjText, isRead, cutoff, fromWord, subjWord, onlyUnread)",
	"if d < cutoff then return false",
	"if onlyUnread and isRead then return false",
	"ignoring case",
	"if fromWord is not \"\" and fromText does not contain fromWord then return false",
	"if subjWord is not \"\" and subjText does not contain subjWord then return false",
	"end ignoring",
	"return true",
	"end keepMail",
}

// listMail: days back, sender contains, subject contains, unread only (1 or
// 0), the most to give, how many of the newest to look at. Records split by
// character 30, fields by 31: id, received, sender, subject, read (1 or 0).
//
// Mail is slow for each message it is asked about, less so for many at once
// (on the owner's inbox about 4 s for one property of 50 messages before it
// has them in memory, 0.5 s for one of one), so it is asked for as little as
// can be: the dates of the newest messages, then, for the block received in
// the window, the one property a filter needs, all at once; then the rest
// only for the messages that will be given.
var listMail = with(append(append(append(append([]string{}, mkdate...), fmtdate...), newest...), keepMail...),
	"on run argv",
	"set cutoff to (current date) - (item 1 of argv as integer) * days",
	"set fromWord to item 2 of argv",
	"set subjWord to item 3 of argv",
	"set onlyUnread to (item 4 of argv is \"1\")",
	"set most to item 5 of argv as integer",
	"set fs to character id 31",
	"set out to {}",
	"with timeout of 30 seconds",
	"set span to my newest(item 6 of argv as integer)",
	"if item 2 of span < item 1 of span then return \"\"",
	"set a to item 1 of span",
	"set b to item 2 of span",
	"tell application \"Mail\" to set ds to date received of messages a thru b of inbox",
	// The window is a block at the newest end: n messages.
	"set n to 0",
	"if item 3 of span then",
	"repeat with k from 1 to count of ds",
	"if item k of ds < cutoff then exit repeat",
	"set n to n + 1",
	"end repeat",
	"set first_ to a",
	"else",
	"repeat with k from (count of ds) to 1 by -1",
	"if item k of ds < cutoff then exit repeat",
	"set n to n + 1",
	"end repeat",
	"set first_ to b - n + 1",
	"end if",
	"if n is 0 then return \"\"",
	"set last_ to first_ + n - 1",
	// The places to give, newest first: those that pass the one filter
	// read for the whole block, or, with none, the newest `most`.
	"set places to {}",
	"if fromWord is not \"\" then",
	"tell application \"Mail\" to set ss to sender of messages first_ thru last_ of inbox",
	"repeat with k from 1 to n",
	"if my keepMail(cutoff, (item k of ss) as text, \"\", false, cutoff, fromWord, \"\", false) then set end of places to first_ + k - 1",
	"end repeat",
	"else if subjWord is not \"\" then",
	"tell application \"Mail\" to set js to subject of messages first_ thru last_ of inbox",
	"repeat with k from 1 to n",
	"set t to item k of js",
	"if t is missing value then set t to \"\"",
	"if my keepMail(cutoff, \"\", t as text, false, cutoff, \"\", subjWord, false) then set end of places to first_ + k - 1",
	"end repeat",
	"else if onlyUnread then",
	"tell application \"Mail\" to set rs to read status of messages first_ thru last_ of inbox",
	"repeat with k from 1 to n",
	"if not (item k of rs) then set end of places to first_ + k - 1",
	"end repeat",
	"else",
	"repeat with k from 1 to n",
	"set end of places to first_ + k - 1",
	"end repeat",
	"end if",
	"if not (item 3 of span) then set places to reverse of places",
	"repeat with p in places",
	"if (count of out) ≥ most then exit repeat",
	"tell application \"Mail\"",
	"set m to message p of inbox",
	"set fromText to (sender of m) as text",
	"set subjText to subject of m",
	"if subjText is missing value then set subjText to \"\"",
	"set isRead to read status of m",
	"set d to item (p - a + 1) of ds",
	"if my keepMail(d, fromText, subjText as text, isRead, cutoff, fromWord, subjWord, onlyUnread) then",
	"set r to \"0\"",
	"if isRead then set r to \"1\"",
	"set end of out to ((id of m) as text) & fs & my fmtdate(d) & fs & fromText & fs & (subjText as text) & fs & r",
	"end if",
	"end tell",
	"end repeat",
	"end timeout",
	"set AppleScript's text item delimiters to (character id 30)",
	"return out as text",
	"end run")

// readMail: a message's id, the most characters of its text. It is looked
// for among the newest 500 messages of the inbox, by place, not by a search.
// Lines: sender, recipients (split by commas), received, subject, then the
// text. Reading leaves the message as read or unread as it was.
var readMail = with(append(append([]string{}, fmtdate...), newest...),
	"on run argv",
	"set wanted to item 1 of argv as integer",
	"with timeout of 30 seconds",
	"set span to my newest(500)",
	"if item 2 of span < item 1 of span then return \"\"",
	"set a to item 1 of span",
	"tell application \"Mail\"",
	"set ids to id of messages a thru (item 2 of span) of inbox",
	"set place to 0",
	"repeat with i from 1 to count of ids",
	"if (item i of ids) is wanted then",
	"set place to a + i - 1",
	"exit repeat",
	"end if",
	"end repeat",
	"if place is 0 then return \"\"",
	"set m to message place of inbox",
	"set tos to {}",
	"repeat with r in to recipients of m",
	"set end of tos to address of r",
	"end repeat",
	"set AppleScript's text item delimiters to \", \"",
	"set head to (sender of m) & linefeed & (tos as text) & linefeed & my fmtdate(date received of m) & linefeed & (subject of m)",
	"set c to content of m",
	"set most to item 2 of argv as integer",
	"if (length of c) > most then set c to text 1 thru most of c",
	"end tell",
	"end timeout",
	"return head & linefeed & c",
	"end run")

// sendMail: subject, body, addresses one per line, then copies one per line.
// It prints ok once Mail has taken the message to send.
var sendMail = []string{
	"on run argv",
	"tell application \"Mail\"",
	"set m to make new outgoing message with properties {subject:(item 1 of argv), content:(item 2 of argv), visible:false}",
	"tell m",
	"repeat with a in paragraphs of (item 3 of argv)",
	"make new to recipient at end of to recipients with properties {address:(a as text)}",
	"end repeat",
	"if (item 4 of argv) is not \"\" then",
	"repeat with a in paragraphs of (item 4 of argv)",
	"make new cc recipient at end of cc recipients with properties {address:(a as text)}",
	"end repeat",
	"end if",
	"end tell",
	"if send m then return \"ok\"",
	"end tell",
	"return \"not sent\"",
	"end run",
}

// findEvent: an event's id. Fields split by character 31: calendar, title,
// start, end, repeats (1 or 0), all day (1 or 0). Empty if there is none.
var findEvent = with(fmtdate,
	"on run argv",
	"set fs to character id 31",
	"tell application \"Calendar\"",
	"repeat with c in calendars",
	"set es to (every event of c whose uid is (item 1 of argv))",
	"if (count of es) > 0 then",
	"set ev to item 1 of es",
	"set r to \"0\"",
	"if recurrence of ev is not missing value and recurrence of ev is not \"\" then set r to \"1\"",
	"set d to \"0\"",
	"if allday event of ev then set d to \"1\"",
	"return (name of c) & fs & (summary of ev) & fs & my fmtdate(start date of ev) & fs & my fmtdate(end date of ev) & fs & r & fs & d",
	"end if",
	"end repeat",
	"end tell",
	"return \"\"",
	"end run")

// updateEvent: id, title, notes, keep notes (1 or 0), then the start's and
// end's parts. A later start moves the end first, so the event is never
// left ending before it starts.
var updateEvent = with(mkdate,
	"on run argv",
	"set s to mkdate(item 5 of argv, item 6 of argv, item 7 of argv, item 8 of argv, item 9 of argv)",
	"set e to mkdate(item 10 of argv, item 11 of argv, item 12 of argv, item 13 of argv, item 14 of argv)",
	"tell application \"Calendar\"",
	"repeat with c in calendars",
	"set es to (every event of c whose uid is (item 1 of argv))",
	"if (count of es) > 0 then",
	"set ev to item 1 of es",
	"if s ≥ (end date of ev) then",
	"set end date of ev to e",
	"set start date of ev to s",
	"else",
	"set start date of ev to s",
	"set end date of ev to e",
	"end if",
	"set summary of ev to (item 2 of argv)",
	"if (item 4 of argv) is \"0\" then set description of ev to (item 3 of argv)",
	"return \"ok\"",
	"end if",
	"end repeat",
	"end tell",
	"return \"\"",
	"end run")

// deleteEvent: an event's id.
var deleteEvent = []string{
	"on run argv",
	"tell application \"Calendar\"",
	"repeat with c in calendars",
	"set es to (every event of c whose uid is (item 1 of argv))",
	"if (count of es) > 0 then",
	"delete (item 1 of es)",
	"return \"ok\"",
	"end if",
	"end repeat",
	"end tell",
	"return \"\"",
	"end run",
}

// dayEvents: a day's year, month and day. Records split by character 30,
// fields by 31: start, end, all day (1 or 0), for every event that overlaps
// the day.
var dayEvents = with(append(append([]string{}, mkdate...), fmtdate...),
	"on run argv",
	"set s to mkdate(item 1 of argv, item 2 of argv, item 3 of argv, 0, 0)",
	"set e to s + 1 * days",
	"set fs to character id 31",
	"set out to {}",
	"tell application \"Calendar\"",
	"repeat with c in calendars",
	"repeat with ev in (every event of c whose start date < e and end date > s)",
	"set d to \"0\"",
	"if allday event of ev then set d to \"1\"",
	"set end of out to my fmtdate(start date of ev) & fs & my fmtdate(end date of ev) & fs & d",
	"end repeat",
	"end repeat",
	"end tell",
	"set AppleScript's text item delimiters to (character id 30)",
	"return out as text",
	"end run")
