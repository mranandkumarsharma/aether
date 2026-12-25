package tools

import (
	"context"
	"slices"
	"testing"
)

// The Mac's tools get their arguments as the runtime checks them, from the
// JSON a model sends: a whole number arrives as int64. A test that hands a
// tool float64 itself once hid that every number was refused.
func TestMacToolsTakeTheArgumentsAModelSends(t *testing.T) {
	r, a, _ := setup(t)
	var given []string
	r.Mac = func(_ context.Context, _ string, args ...string) (string, error) {
		given = args[slices.Index(args, "--")+1:]
		return "", nil
	}
	a.Tools = append(a.Tools, "calendar_list", "calendar_free")
	for _, c := range []struct {
		tool, args string
		want       []string
	}{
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
}
