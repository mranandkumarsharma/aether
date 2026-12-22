package config

import "runtime/debug"

// Stamp is the release's version, set when a release is built:
// -ldflags "-X aether/internal/config.Stamp=1.2.0".
var Stamp string

// Version names this build: the release's version, or for a build from
// source the commit it was built from, with "+changes" if files had changed.
// Two programs of one build give the same version.
func Version() string {
	if Stamp != "" {
		return Stamp
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	var commit string
	changed := false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			commit = s.Value
		case "vcs.modified":
			changed = s.Value == "true"
		}
	}
	if len(commit) < 7 {
		return "dev"
	}
	v := "dev-" + commit[:7]
	if changed {
		v += "+changes"
	}
	return v
}
