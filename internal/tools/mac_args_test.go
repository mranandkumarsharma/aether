package tools

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// The Mac's tools get their arguments as the runtime checks them, from the
// JSON a model sends: a whole number arrives as int64. A test that hands a
// tool float64 itself once hid that every number was refused.
func TestMacToolsTakeTheArgumentsAModelSends(t *testing.T) {
	r, a, _ := setup(t)
	var given []string
	reply := ""
	r.Mac = func(_ context.Context, _ string, args ...string) (string, error) {
		given = args[slices.Index(args, "--")+1:]
		return reply, nil
	}
	a.Tools = append(a.Tools, "mail_list", "mail_read", "calendar_list", "calendar_free")
	for _, c := range []struct {
		tool, args string
		want       []string
	}{
		{"mail_list", `{"days":30,"limit":50}`, []string{"30", "", "", "0", "50", "100"}},
		{"mail_list", `{"from":"Isha Singh"}`, []string{"7", "Isha Singh", "", "0", "20", "100"}},
		{"mail_list", `{"unread":true,"days":2}`, []string{"2", "", "", "1", "20", "100"}},
		{"calendar_list", `{"days":3}`, []string{"3"}},
		{"calendar_free", `{"day":"2026-12-22","minutes":15}`, []string{"2026", "12", "22"}},
	} {
		given = nil
		if _, err := invoke(r, a, c.tool, c.args); err != nil {
			t.Errorf("%s %s: %v", c.tool, c.args, err)
			continue
		}
		if !slices.Equal(given, c.want) {
			t.Errorf("%s %s: given %q, want %q", c.tool, c.args, given, c.want)
		}
	}
	reply = "Ana <ana@x.org>\nme@x.org\n2026-12-22 10:00\nHi\nHello."
	if out, err := invoke(r, a, "mail_read", `{"id":18497}`); err != nil || !strings.Contains(out, "Hello.") || given[0] != "18497" {
		t.Errorf("mail_read: %q %v %q", out, err, given)
	}
	for _, bad := range []string{`{"days":0}`, `{"days":400}`, `{"limit":2.5}`} {
		if _, err := invoke(r, a, "mail_list", bad); err == nil {
			t.Errorf("mail_list %s: no error", bad)
		}
	}
}
