package notify

import (
	"context"
	"errors"
	"strings"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

func TestANotificationGoesToThePhoneOnlyWhenAsked(t *testing.T) {
	var desk, phone []string
	run := func(phoneSend Send, args toolkit.Args) string {
		t.Helper()
		tl := Tools(func(_ context.Context, title, message string) error {
			desk = append(desk, title+": "+message)
			return nil
		}, phoneSend)[0]
		out, err := tl.Run(context.Background(), agent.Agent{}, args, execution.Call{})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	toPhone := func(_ context.Context, title, message string) error {
		phone = append(phone, title+": "+message)
		return nil
	}
	if out := run(toPhone, toolkit.Args{"message": "done"}); out != "Notification shown." || len(phone) != 0 {
		t.Fatalf("%q, phone %v", out, phone)
	}
	if out := run(toPhone, toolkit.Args{"message": "brief", "title": "Morning", "phone": true}); out != "Notification shown, and sent to the phone." ||
		len(phone) != 1 || phone[0] != "Morning: brief" {
		t.Fatalf("%q, phone %v", out, phone)
	}
	// No phone, or the phone failing: the desktop notification still shows.
	out := run(func(context.Context, string, string) error { return ErrNoPhone }, toolkit.Args{"message": "x", "phone": true})
	if !strings.Contains(out, "not sent to the phone: no phone is paired") || len(desk) != 3 {
		t.Fatalf("%q, desk %v", out, desk)
	}
	if out := run(nil, toolkit.Args{"message": "x", "phone": true}); !strings.Contains(out, "not sent to a phone") {
		t.Fatalf("%q", out)
	}
	if _, err := Tools(func(context.Context, string, string) error { return errors.New("no centre") }, nil)[0].
		Run(context.Background(), agent.Agent{}, toolkit.Args{"message": "x"}, execution.Call{}); err == nil {
		t.Fatal("a desktop failure is not an error")
	}
}
