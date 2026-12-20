package main

import (
	"strings"
	"testing"
)

func TestTheServiceFileStartsTheDaemonWithItsSettings(t *testing.T) {
	text := launchAgent("/Users/me/aether/bin/aetherd", map[string]string{
		"AETHER_PUBLIC_URL": "https://my-mac.example.ts.net",
		"PATH":              "/usr/bin:/bin&<odd>",
	}, "/Users/me/Library/Logs/Aether/aetherd.log")
	for _, want := range []string{
		"<string>com.aether.daemon</string>",
		"<string>/Users/me/aether/bin/aetherd</string>",
		"<string>-notify</string>",
		"<key>AETHER_PUBLIC_URL</key>\n\t\t<string>https://my-mac.example.ts.net</string>",
		"<string>/usr/bin:/bin&amp;&lt;odd&gt;</string>",
		"<key>KeepAlive</key>\n\t<true/>",
		"<key>RunAtLoad</key>\n\t<true/>",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "&<odd>") {
		t.Error("a setting was not escaped")
	}
	if got := serviceState("\tstate = running\n\tpid = 4242\n"); got != "running, pid 4242" {
		t.Errorf("state = %q", got)
	}
}
