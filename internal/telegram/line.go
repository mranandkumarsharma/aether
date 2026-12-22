package telegram

import (
	"encoding/json"
	"net/url"
	"strings"
)

// Line is the short line a phone is shown for an agent's call: what the tool
// does and to what, from the call's arguments. It never holds a mail's body,
// a file's contents or a note's text, since the message passes through
// Telegram's servers. A tool it does not know is named and no more.
func Line(tool, arguments string) string {
	var args map[string]any
	_ = json.Unmarshal([]byte(arguments), &args)
	s := func(name string) string {
		v, _ := args[name].(string)
		return clip(strings.Join(strings.Fields(v), " "), 80)
	}
	host := func() string {
		if u, err := url.Parse(s("url")); err == nil && u.Host != "" {
			return u.Host
		}
		return "a site"
	}
	var line string
	switch tool {
	case "mail_send":
		line = "Send an email to " + s("to") + ": " + s("subject")
	case "mail_draft":
		line = "Open an email draft to " + s("to") + ": " + s("subject")
	case "write_file":
		line = "Write the file " + s("path")
	case "edit_file":
		line = "Change the file " + s("path")
	case "move_file":
		line = "Move " + s("from") + " to " + s("to")
	case "trash_file":
		line = "Move " + s("path") + " to the Trash"
	case "make_folder":
		line = "Make the folder " + s("path")
	case "run_command":
		line = "Run the command " + s("name")
	case "http_request":
		line = "Send a " + strings.ToUpper(s("method")) + " request to " + host()
	case "web_fetch":
		line = "Read a page of " + host()
	case "reminders_add":
		line = "Add a reminder: " + s("title")
	case "calendar_add":
		line = "Add a calendar event: " + s("title") + ", " + s("start")
	case "calendar_update":
		line = "Change a calendar event"
	case "calendar_delete":
		line = "Delete a calendar event"
	case "notes_add":
		line = "Make a note: " + s("title")
	case "remember":
		line = "Remember something for later"
	case "notify":
		line = "Send a notification to your phone"
	case "clipboard_copy":
		line = "Put text on the clipboard"
	case "open_link":
		if s("url") != "" {
			line = "Open a page of " + host()
		} else {
			line = "Open the app " + s("app")
		}
	default:
		line = "Use the tool " + clip(tool, 60)
	}
	return strings.TrimSuffix(strings.TrimSpace(line), ":")
}

// pageOnly are the calls answered only on the page: they send something
// away or delete something, and a phone that is not the owner's must not be
// able to make them happen. Tools from MCP servers are such too.
var pageOnly = map[string]bool{
	"mail_send": true, "calendar_delete": true, "trash_file": true, "run_command": true, "http_request": true,
	// Asked only when it would send an agent's words to the phone.
	"notify": true,
}

// PageOnly reports whether a call of the tool is answered only on the page.
// builtin says whether the tool is one of Aether's own; any other (an MCP
// server's, an agent's own Python tool) is answered on the page.
func PageOnly(tool string, builtin bool) bool {
	return !builtin || pageOnly[tool]
}
