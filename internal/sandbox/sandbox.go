// Package sandbox runs a program under a macOS sandbox profile. Every process
// the program starts inherits the sandbox. Commands, Python tools, and MCP
// servers are run this way.
//
// Whatever the program does:
//
//   - It writes only in the folders it is given, the temporary folders, and the
//     caches tools keep (~/Library/Caches, ~/.cache, ~/.npm).
//   - It reads nothing of Aether's data, nor the places credentials are kept:
//     SSH and GPG keys, the Keychains, and cloud and registry logins.
//   - With Loopback it reaches no other computer: only this Mac's loopback
//     address. Names other than localhost do not resolve, so nothing leaves
//     through name lookups either. With Any it may reach any computer: the
//     sandbox cannot limit that to some hosts.
//   - It reaches no program outside the sandbox that would act for it: it
//     opens and scripts no app, starts no job, changes no settings, and
//     reaches no socket file (an SSH agent, Docker), clipboard, or terminal.
//
// It can still see what other programs of the user were started with,
// variables included: macOS has no rule against that.
//
// Paths are passed as parameters, never written into the profile, so no
// folder name can change its meaning. In a profile the last matching rule
// wins, so the refusals come last.
package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Exec is the program that applies a profile.
const Exec = "/usr/bin/sandbox-exec"

// Network says what other computers a sandboxed program may reach.
type Network int

const (
	// Loopback allows only this Mac's loopback address.
	Loopback Network = iota
	// Any allows every computer.
	Any
	// None allows no network at all, not even this Mac's loopback address.
	None
)

// Policy is what one program may do.
type Policy struct {
	// Writable are the folders it may change, besides the temporary folders
	// and caches.
	Writable []string
	// Protected is Aether's data folder, which it may neither read nor write.
	Protected string
	Network   Network
	// HideHome refuses reading anything in the home folder but Readable,
	// besides the refusals every policy has.
	HideHome bool
	Readable []string
	// Home and Tmp are the user's home and temporary folders; For fills them in.
	Home, Tmp string
}

// For makes a policy with the user's home and temporary folders, each by its
// real location.
func For(protected string, network Network, writable ...string) (Policy, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Policy{}, err
	}
	p := Policy{Writable: writable, Protected: protected, Network: network, Home: home, Tmp: os.TempDir()}
	for _, dir := range []*string{&p.Tmp, &p.Home, &p.Protected} {
		if real, err := filepath.EvalSymlinks(*dir); err == nil {
			*dir = real
		}
	}
	for _, list := range [][]string{p.Writable, p.Readable} {
		for i, dir := range list {
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				list[i] = real
			}
		}
	}
	// The per-user temporary folder, .../T, sits beside the per-user cache,
	// .../C, which compilers use too.
	if filepath.Base(p.Tmp) == "T" {
		p.Tmp = filepath.Dir(p.Tmp)
	}
	return p, nil
}

// Available says whether programs can be sandboxed on this Mac.
func Available() bool {
	_, err := os.Stat(Exec)
	return err == nil
}

// Wrap returns the command line that runs argv inside the sandbox.
func (p Policy) Wrap(argv []string) ([]string, error) {
	if !Available() {
		return nil, errors.New("the sandbox is not available on this Mac, so the program was not run")
	}
	if len(argv) == 0 {
		return nil, errors.New("nothing to run")
	}
	for _, dir := range slices.Concat([]string{p.Tmp, p.Home, p.Protected}, p.Writable, p.Readable) {
		if !filepath.IsAbs(dir) {
			return nil, errors.New("the sandbox needs absolute folders")
		}
	}
	out := []string{Exec, "-p", p.profile(), "-D", "TMP=" + p.Tmp, "-D", "HOME=" + p.Home, "-D", "AETHER=" + p.Protected}
	for i, dir := range p.Writable {
		out = append(out, "-D", fmt.Sprintf("W%d=%s", i, dir))
	}
	for i, dir := range p.Readable {
		out = append(out, "-D", fmt.Sprintf("R%d=%s", i, dir))
	}
	return append(out, argv...), nil
}

// profile is the profile for this policy. Only the number of writable folders
// and the network setting change its text; the folders are parameters.
func (p Policy) profile() string {
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n\n(deny file-write*)\n(allow file-write*\n")
	for i := range p.Writable {
		fmt.Fprintf(&b, "  (subpath (param \"W%d\"))\n", i)
	}
	b.WriteString(`  (subpath (param "TMP"))
  (subpath "/private/tmp")
  (subpath (string-append (param "HOME") "/Library/Caches"))
  (subpath (string-append (param "HOME") "/.cache"))
  (subpath (string-append (param "HOME") "/.npm"))
  (literal "/dev/null") (literal "/dev/zero") (literal "/dev/dtracehelper")
  (regex #"^/dev/fd/[0-9]+$"))
`)
	switch p.Network {
	case Loopback:
		b.WriteString(`
(deny network*)
(allow network-outbound (remote ip "localhost:*"))
(allow network-bind network-inbound (local ip "localhost:*"))
`)
	case Any:
		// Name lookups go through a socket file of the system's.
		b.WriteString(`
(deny network-outbound (remote unix-socket))
(allow network-outbound (literal "/private/var/run/mDNSResponder"))
`)
	case None:
		// It only computes, so it needs no system service but the one that
		// knows the user's name.
		b.WriteString(`
(deny network*)
(deny mach-lookup)
(allow mach-lookup (global-name "com.apple.system.opendirectoryd.libinfo"))
`)
	}
	// What it asks another program to do is done outside the sandbox, so the
	// ways of asking are closed: opening apps, scripting them, starting jobs,
	// and changing their settings. Nor may it reach the clipboard, a terminal,
	// where text can be typed, or programs that are not its own.
	b.WriteString(`
(deny lsopen appleevent-send job-creation user-preference-write)
(deny mach-lookup (global-name "com.apple.pasteboard.1"))
(deny file-read* file-write* file-ioctl (literal "/dev/tty") (regex #"^/dev/ttys[0-9]+$"))
(deny signal mach-priv-task-port)
(allow signal mach-priv-task-port (target same-sandbox))
`)
	if p.HideHome {
		b.WriteString("\n(deny file-read* (subpath (param \"HOME\")))\n(allow file-read*\n")
		for i := range p.Readable {
			fmt.Fprintf(&b, "  (subpath (param \"R%d\"))\n", i)
		}
		for i := range p.Writable {
			fmt.Fprintf(&b, "  (subpath (param \"W%d\"))\n", i)
		}
		b.WriteString("  (subpath (string-append (param \"HOME\") \"/Library/Caches\")))\n")
	}
	b.WriteString(`
(deny file-read* file-write*
  (subpath (param "AETHER"))
  (subpath (string-append (param "HOME") "/.ssh"))
  (subpath (string-append (param "HOME") "/.gnupg"))
  (subpath (string-append (param "HOME") "/.aws"))
  (subpath (string-append (param "HOME") "/.azure"))
  (subpath (string-append (param "HOME") "/.config/gcloud"))
  (subpath (string-append (param "HOME") "/.config/gh"))
  (subpath (string-append (param "HOME") "/.docker"))
  (subpath (string-append (param "HOME") "/.kube"))
  (subpath (string-append (param "HOME") "/Library/Keychains"))
  (literal (string-append (param "HOME") "/.netrc"))
  (literal (string-append (param "HOME") "/.npmrc"))
  (literal (string-append (param "HOME") "/.pypirc"))
  (literal (string-append (param "HOME") "/.git-credentials")))
`)
	return b.String()
}
