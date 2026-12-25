package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// CI is started again only when GitHub had no machine for it: never when its
// tests ran, and never over a newer push.
func TestCIIsRetriedOnlyWhenNoTestRan(t *testing.T) {
	// A stand-in for gh: each question about the run takes the next answer.
	const gh = `#!/bin/sh
case "$*" in
*rerun*) echo rerun >> "$STATE/reruns" ;;
*/jobs*) cat "$STATE/ran" ;;
*workflows*) cat "$STATE/newest" ;;
*) head -1 "$STATE/runs"; if [ "$(wc -l < "$STATE/runs")" -gt 1 ]; then sed 1d "$STATE/runs" > "$STATE/next"; mv "$STATE/next" "$STATE/runs"; fi ;;
esac
`
	failed := func(try string) string { return "completed failure " + try + " 9 main" }
	for name, c := range map[string]struct {
		runs        []string
		ran, newest string
		reruns      int
		says        string
	}{
		"no machine, then passes":  {[]string{failed("1"), "queued none 2 9 main", "in_progress none 2 9 main", "completed success 2 9 main"}, "0", "77", 1, "try 2 ended: success"},
		"no machine, twice":        {[]string{failed("1"), failed("2"), "completed success 3 9 main"}, "0", "77", 2, "try 3 ended: success"},
		"never a machine":          {[]string{failed("1"), failed("2"), failed("3"), failed("4")}, "0", "77", 3, "giving up"},
		"a test failed":            {[]string{failed("1")}, "1", "77", 0, "a person should look"},
		"a newer push":             {[]string{failed("1")}, "0", "78", 0, "run 78 is newer"},
		"cancelled by a newer one": {[]string{"completed cancelled 1 9 main"}, "0", "78", 0, "ended: cancelled"},
		"replaced while waiting":   {[]string{failed("1"), "queued none 2 9 main", "completed cancelled 2 9 main"}, "0", "77", 1, "try 2 ended: cancelled"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for file, text := range map[string]string{"gh": gh, "runs": strings.Join(c.runs, "\n") + "\n", "ran": c.ran, "newest": c.newest} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("../scripts/ci-retry.sh", "77")
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "STATE="+dir, "PAUSE=0")
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), c.says) {
				t.Errorf("%v: %s", err, out)
			}
			reruns, _ := os.ReadFile(filepath.Join(dir, "reruns"))
			if n := strings.Count(string(reruns), "rerun"); n != c.reruns {
				t.Errorf("started again %d times, want %d: %s", n, c.reruns, out)
			}
		})
	}
}
