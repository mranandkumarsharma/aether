package main

import (
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// serviceLabel names Aether's background service to launchd.
const serviceLabel = "com.aether.daemon"

// serviceSettings are the settings the daemon is started with, copied from
// this shell when the service is installed. None is a secret: they are written
// to a file, and keys belong in the Keychain.
var serviceSettings = []string{"AETHER_HOME", "AETHER_ADDR", "AETHER_PUBLIC_URL", "AETHER_TLS_CERT", "AETHER_TLS_KEY",
	"AETHER_IMAP_ADDR", "AETHER_LOCAL_URL", "AETHER_LOCAL_REASONING", "PATH"}

// runService installs Aether as a background service that starts at login
// and starts again if it stops, removes it, or says how it is.
func runService(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: aether service install [-public-url URL] [-print] | uninstall | status")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist")
	target := "gui/" + strconv.Itoa(os.Getuid())
	switch args[0] {
	case "install":
		flags := flag.NewFlagSet("service install", flag.ContinueOnError)
		public := flags.String("public-url", os.Getenv("AETHER_PUBLIC_URL"), "the https address people use from other computers")
		show := flags.Bool("print", false, "print the service file and install nothing")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		program, err := daemonProgram()
		if err != nil {
			return err
		}
		env := serviceEnv()
		if *public != "" {
			env["AETHER_PUBLIC_URL"] = *public
		}
		logs := filepath.Join(home, "Library", "Logs", "Aether")
		text := launchAgent(program, env, filepath.Join(logs, "aetherd.log"))
		if *show {
			fmt.Print(text)
			return nil
		}
		if err := os.MkdirAll(logs, 0o700); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(plist, []byte(text), 0o644); err != nil {
			return err
		}
		// A service installed before is replaced.
		_ = exec.Command("/bin/launchctl", "bootout", target+"/"+serviceLabel).Run()
		if out, err := exec.Command("/bin/launchctl", "bootstrap", target, plist).CombinedOutput(); err != nil {
			return fmt.Errorf("start the service: %s", strings.TrimSpace(string(out)))
		}
		fmt.Printf("Aether now runs in the background and starts at login.\nService: %s\nLogs: %s\n", plist, filepath.Join(logs, "aetherd.log"))
		return nil
	case "uninstall":
		_ = exec.Command("/bin/launchctl", "bootout", target+"/"+serviceLabel).Run()
		if err := os.Remove(plist); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Println("Aether no longer runs in the background.")
		return nil
	case "status":
		out, err := exec.Command("/bin/launchctl", "print", target+"/"+serviceLabel).Output()
		if err != nil {
			if _, statErr := os.Stat(plist); statErr == nil {
				fmt.Println("installed, not running")
			} else {
				fmt.Println("not installed")
			}
			return nil
		}
		fmt.Println(serviceState(string(out)))
		return nil
	}
	return errors.New("usage: aether service install [-public-url URL] [-print] | uninstall | status")
}

// serviceEnv gives the settings this shell has.
func serviceEnv() map[string]string {
	env := map[string]string{}
	for _, k := range serviceSettings {
		// Empty is no setting, but for this one, which then means none.
		if v, ok := os.LookupEnv(k); v != "" || ok && k == "AETHER_LOCAL_URL" {
			env[k] = v
		}
	}
	return env
}

// daemonProgram is aetherd, beside this program.
func daemonProgram() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	return daemonBeside(self)
}

// daemonBeside finds aetherd beside self.
func daemonBeside(self string) (string, error) {
	// Beside the name aether was run by first, such as Homebrew's bin
	// folder, whose links survive an upgrade; the versioned folder they
	// point into does not.
	tried := []string{filepath.Join(filepath.Dir(self), "aetherd")}
	if real, err := filepath.EvalSymlinks(self); err == nil {
		tried = append(tried, filepath.Join(filepath.Dir(real), "aetherd"))
	}
	for _, program := range tried {
		if _, err := os.Stat(program); err == nil {
			return program, nil
		}
	}
	return "", fmt.Errorf("aetherd is not beside aether (%s); build both into one folder", tried[len(tried)-1])
}

// launchAgent writes the service file: the daemon with notifications on, the
// settings given, started at login and again whenever it stops.
func launchAgent(program string, env map[string]string, log string) string {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var vars strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&vars, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", esc(k), esc(env[k]))
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + serviceLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + esc(program) + `</string>
		<string>-notify</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
` + vars.String() + `	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>` + esc(log) + `</string>
	<key>StandardErrorPath</key>
	<string>` + esc(log) + `</string>
</dict>
</plist>
`
}

var statePattern = regexp.MustCompile(`(?m)^\s*(state|pid) = (\S+)`)

// serviceState reads launchctl's description of the service.
func serviceState(text string) string {
	state, pid := "loaded", ""
	for _, m := range statePattern.FindAllStringSubmatch(text, -1) {
		if m[1] == "state" {
			state = m[2]
		} else {
			pid = m[2]
		}
	}
	if pid != "" {
		return state + ", pid " + pid
	}
	return state
}
