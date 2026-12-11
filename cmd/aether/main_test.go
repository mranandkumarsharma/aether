package main

import "testing"

func TestPrintableAndDashboardURL(t *testing.T) {
	if got := printable("a\x1b[2Kb‮c\U000E0041\nd"); got != "a[2Kb\\u{202E}c\\u{E0041}\nd" {
		t.Errorf("printable = %q", got)
	}
	if !dashboardURL.MatchString("http://127.0.0.1:7878/ui/#code=ab12") {
		t.Error("refused a real address")
	}
	for _, bad := range []string{
		`http://127.0.0.1:1/ui/#code=a" & (do shell script "x") & "`,
		"http://evil.example/ui/#code=ab",
	} {
		if dashboardURL.MatchString(bad) {
			t.Errorf("accepted %s", bad)
		}
	}
}
