package main

import (
	"maps"
	"os"
	"path/filepath"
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

// Under Homebrew, aether and aetherd are links in bin to a folder named by
// version; the service must name the link, which an upgrade keeps.
func TestTheServiceNamesADaemonThatSurvivesAnUpgrade(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	cellar := filepath.Join(root, "Cellar", "aether", "1.0", "bin")
	bin := filepath.Join(root, "bin")
	for _, dir := range []string{cellar, bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"aether", "aetherd"} {
		if err := os.WriteFile(filepath.Join(cellar, name), nil, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(cellar, name), filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := daemonBeside(filepath.Join(bin, "aether")); err != nil || got != filepath.Join(bin, "aetherd") {
		t.Errorf("Homebrew: %q, %v", got, err)
	}
	// A link to aether alone, elsewhere: the daemon beside the real one.
	alone := filepath.Join(root, "alone")
	os.MkdirAll(alone, 0o700)
	if err := os.Symlink(filepath.Join(cellar, "aether"), filepath.Join(alone, "aether")); err != nil {
		t.Fatal(err)
	}
	if got, err := daemonBeside(filepath.Join(alone, "aether")); err != nil || got != filepath.Join(cellar, "aetherd") {
		t.Errorf("a link alone: %q, %v", got, err)
	}
	if _, err := daemonBeside(filepath.Join(root, "nowhere", "aether")); err == nil {
		t.Error("found a daemon that is not there")
	}
}

// The service gets the settings of this shell that are no secret; a key set
// here would be written to a file.
func TestTheServiceKeepsThisShellsSettings(t *testing.T) {
	for _, k := range serviceSettings {
		t.Setenv(k, "")
	}
	t.Setenv("AETHER_IMAP_ADDR", "imap.example.com:993")
	t.Setenv("AETHER_LOCAL_URL", "") // none, on purpose
	t.Setenv("AETHER_LOCAL_REASONING", "low")
	t.Setenv("GROQ_API_KEY", "gsk_secret")
	t.Setenv("AETHER_MAIL_PASSWORD", "secret")
	got := serviceEnv()
	want := map[string]string{"AETHER_IMAP_ADDR": "imap.example.com:993", "AETHER_LOCAL_URL": "", "AETHER_LOCAL_REASONING": "low"}
	if !maps.Equal(got, want) {
		t.Errorf("env = %v", got)
	}
}
