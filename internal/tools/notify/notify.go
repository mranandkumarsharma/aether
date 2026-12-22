// Package notify implements notify, which shows a notification on the Mac, so
// that a workflow can say when something failed without anyone watching it.
package notify

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

const (
	maxTitle   = 80
	maxMessage = 400
	// defaultTitle is shown when none is given.
	defaultTitle = "Aether"
)

// Send shows a notification. It is a parameter so that tests show none.
type Send func(ctx context.Context, title, message string) error

// ErrNoPhone is what a phone Send gives when no phone is paired.
var ErrNoPhone = errors.New("no phone is paired: run aether telegram pair")

// Tools returns notify. phone sends to the owner's phone, and is nil for an
// account that has none.
//
// A notification changes nothing on the Mac and can be repeated, so it needs no
// approval, and an unattended workflow can use it. Only an agent that was given
// the tool can, and the number of calls is bounded by the run's own limits. The
// text is shown as plain text and is never read as a command. Sent to the
// phone too, it leaves the Mac, through Telegram's servers: only when the call
// says so, and such a call is not quiet.
func Tools(send, phone Send) []toolkit.Tool {
	return []toolkit.Tool{{
		Name: "notify", Version: "2", ReadOnly: true, Quiet: true,
		Loud:        func(args toolkit.Args) bool { b, _ := args["phone"].(bool); return b },
		Description: "Show a notification on the user's Mac, such as to say that something failed.",
		Params: []toolkit.Param{
			{Name: "message", Kind: "string", Required: true, Description: fmt.Sprintf("What to say, up to %d characters.", maxMessage)},
			{Name: "title", Kind: "string", Description: fmt.Sprintf("A heading, up to %d characters. Aether if omitted.", maxTitle)},
			{Name: "phone", Kind: "boolean", Description: "Also send it to the user's phone through Telegram, if paired. Only when the user asked for it; off if omitted."},
		},
		Timeout: 10 * time.Second, MaxOutput: 200,
		Run: func(ctx context.Context, _ agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
			message, _ := args["message"].(string)
			title, _ := args["title"].(string)
			if title == "" {
				title = defaultTitle
			}
			message, title = tidy(message), tidy(title)
			if message == "" {
				return "", errors.New("message is empty")
			}
			if n := len([]rune(message)); n > maxMessage {
				return "", fmt.Errorf("message is %d characters; the most is %d", n, maxMessage)
			}
			if n := len([]rune(title)); n > maxTitle {
				return "", fmt.Errorf("title is %d characters; the most is %d", n, maxTitle)
			}
			if err := send(ctx, title, message); err != nil {
				return "", err
			}
			if toPhone, _ := args["phone"].(bool); toPhone {
				if phone == nil {
					return "Notification shown; not sent to a phone: " + ErrNoPhone.Error(), nil
				}
				if err := phone(ctx, title, message); err != nil {
					return "Notification shown; not sent to the phone: " + err.Error(), nil
				}
				return "Notification shown, and sent to the phone.", nil
			}
			return "Notification shown.", nil
		},
	}}
}

// tidy removes control characters other than a new line, which a notification
// cannot show, and spaces at the ends.
func tidy(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, s))
}

// script reads its text from its arguments, so that nothing the text says can
// become part of the script.
var script = []string{
	"on run argv",
	"display notification (item 1 of argv) with title (item 2 of argv)",
	"end run",
}

// osascriptArgs runs a script with the message and title as its arguments.
func osascriptArgs(lines []string, message, title string) []string {
	args := make([]string, 0, 2*len(lines)+3)
	for _, line := range lines {
		args = append(args, "-e", line)
	}
	// "--" ends the options, so that text beginning with "-" is still text.
	return append(args, "--", message, title)
}

// Desktop shows a notification with the Mac's own tool.
func Desktop(ctx context.Context, title, message string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("notifications are available on macOS only")
	}
	if out, err := exec.CommandContext(ctx, "/usr/bin/osascript", osascriptArgs(script, message, title)...).CombinedOutput(); err != nil {
		return fmt.Errorf("could not show the notification: %v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
