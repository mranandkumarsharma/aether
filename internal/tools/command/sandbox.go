package command

import (
	"errors"
	"os"
	"path/filepath"
)

// sandboxExec runs a program under a macOS sandbox profile. Every process the
// command starts inherits the sandbox.
const sandboxExec = "/usr/bin/sandbox-exec"

// profile limits a command, whatever its program does:
//
//   - It writes only in its own folder, the temporary folders, and the caches
//     build tools keep (~/Library/Caches, ~/.cache).
//   - It reads nothing of Aether's data, nor the places credentials are kept:
//     SSH and GPG keys, the Keychains, and cloud and registry logins.
//   - It reaches no other computer: only this Mac's loopback address, for
//     tests that start a local server. Names other than localhost do not
//     resolve, so nothing leaves through name lookups either.
//
// Paths are passed as parameters, never written into the profile, so no
// folder name can change its meaning. In a profile the last matching rule
// wins, so the refusals come last.
const profile = `(version 1)
(allow default)

(deny file-write*)
(allow file-write*
  (subpath (param "WORK"))
  (subpath (param "TMP"))
  (subpath "/private/tmp")
  (subpath (string-append (param "HOME") "/Library/Caches"))
  (subpath (string-append (param "HOME") "/.cache"))
  (literal "/dev/null") (literal "/dev/zero") (literal "/dev/tty") (literal "/dev/dtracehelper")
  (regex #"^/dev/fd/[0-9]+$") (regex #"^/dev/ttys[0-9]+$"))

(deny network*)
(allow network-outbound (remote ip "localhost:*"))
(allow network-bind network-inbound (local ip "localhost:*"))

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
`

// places are the folders a profile names, each by its real location.
type places struct {
	work, tmp, home, aether string
}

// placesFor finds the folders for a command run in work, with Aether's data
// in aether.
func placesFor(work, aether string) (places, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return places{}, err
	}
	p := places{work: work, tmp: os.TempDir(), home: home, aether: aether}
	for _, dir := range []*string{&p.tmp, &p.home, &p.aether} {
		if real, err := filepath.EvalSymlinks(*dir); err == nil {
			*dir = real
		}
	}
	// The per-user temporary folder, .../T, sits beside the per-user cache,
	// .../C, which compilers use too.
	if filepath.Base(p.tmp) == "T" {
		p.tmp = filepath.Dir(p.tmp)
	}
	return p, nil
}

// sandboxed returns the command line that runs argv inside the sandbox.
func sandboxed(p places, argv []string) ([]string, error) {
	if _, err := os.Stat(sandboxExec); err != nil {
		return nil, errors.New("the command sandbox is not available on this Mac, so the command was not run")
	}
	for _, dir := range []string{p.work, p.tmp, p.home, p.aether} {
		if !filepath.IsAbs(dir) {
			return nil, errors.New("the command sandbox needs absolute folders")
		}
	}
	return append([]string{sandboxExec, "-p", profile,
		"-D", "WORK=" + p.work, "-D", "TMP=" + p.tmp, "-D", "HOME=" + p.home, "-D", "AETHER=" + p.aether,
	}, argv...), nil
}
