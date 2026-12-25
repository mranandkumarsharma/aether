package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"aether/internal/agent"
)

// Grants are what an admin lets a member's agents reach outside Aether. Every
// agent acts with this Mac account's permissions, so without a grant a
// member's agent reaches nothing: no folder, web site, command, or
// notification. Admins' agents are not limited by grants.
type Grants struct {
	// Read are folders the agents may read, and folder triggers may watch.
	Read []string `json:"read,omitempty"`
	// Write are folders the agents may also change, with approval.
	Write []string `json:"write,omitempty"`
	// Hosts are web sites the agents may read and send to.
	Hosts []string `json:"hosts,omitempty"`
	// Commands are the programs the agents may run, with approval.
	Commands []agent.Command `json:"commands,omitempty"`
	// Notify lets the agents show notifications on this Mac.
	Notify bool `json:"notify,omitempty"`
}

const (
	maxGrantFolders  = 20
	maxGrantHosts    = 50
	maxGrantCommands = 20
)

var (
	validHost    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	validCommand = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
)

// Check says whether grants are well formed: full, clean folder paths; plain
// host names; commands with a name and an absolute program.
func (g Grants) Check() error {
	if len(g.Read) > maxGrantFolders || len(g.Write) > maxGrantFolders || len(g.Hosts) > maxGrantHosts || len(g.Commands) > maxGrantCommands {
		return fmt.Errorf("%w: too many grants", ErrInvalid)
	}
	for _, p := range slices.Concat(g.Read, g.Write) {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" {
			return fmt.Errorf("%w: folder %q must be a full path, not the whole disk", ErrInvalid, p)
		}
	}
	for _, h := range g.Hosts {
		if !validHost.MatchString(h) {
			return fmt.Errorf("%w: %q is not a web site's name, such as example.com", ErrInvalid, h)
		}
	}
	for _, c := range g.Commands {
		if !validCommand.MatchString(c.Name) || len(c.Argv) == 0 || !filepath.IsAbs(c.Argv[0]) {
			return fmt.Errorf("%w: command %q needs a short name and a program given by its full path", ErrInvalid, c.Name)
		}
	}
	return nil
}

// within says whether a resolved folder is one of the roots, or inside one.
// Roots are resolved too, so that a link cannot stand in for another place.
func within(path string, roots []string) bool {
	for _, r := range roots {
		if real, err := filepath.EvalSymlinks(r); err == nil {
			r = real
		}
		if path == r || strings.HasPrefix(path, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// resolve gives a folder's real path, when it exists.
func resolve(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

// Allow says whether an agent stays within the grants: every folder, web
// site, command, and tool it is given. Its folders are already resolved.
func (g Grants) Allow(a agent.Agent) error {
	readable := slices.Concat(g.Read, g.Write)
	switch {
	case len(a.Custom) > 0:
		return errors.New("Python tools are for admins")
	case len(a.Options.MCP) > 0:
		return errors.New("MCP servers are for admins")
	}
	for _, p := range a.AllowedPaths {
		if !within(resolve(p), readable) {
			return fmt.Errorf("an admin has not allowed the folder %s", p)
		}
	}
	for _, p := range a.WritePaths {
		if !within(resolve(p), g.Write) {
			return fmt.Errorf("an admin has not allowed changing the folder %s", p)
		}
	}
	for _, dir := range []string{a.Options.CommandDir, a.Options.SkillsDir} {
		if dir != "" && !within(resolve(dir), readable) {
			return fmt.Errorf("an admin has not allowed the folder %s", dir)
		}
	}
	for _, h := range a.Options.Hosts {
		if !slices.Contains(g.Hosts, strings.ToLower(h)) {
			return fmt.Errorf("an admin has not allowed the web site %s", h)
		}
	}
	for _, c := range a.Options.Commands {
		if !slices.ContainsFunc(g.Commands, func(k agent.Command) bool { return k.Name == c.Name && slices.Equal(k.Argv, c.Argv) }) {
			return fmt.Errorf("an admin has not allowed the command %s", c.Name)
		}
	}
	if slices.Contains(a.Tools, "run_python") {
		return errors.New("running code is for admins")
	}
	for _, t := range a.Tools {
		if slices.Contains(macTools, t) {
			return errors.New("Reminders, Calendar, Notes, Mail and the Mac's other apps are for admins")
		}
	}
	if slices.Contains(a.Tools, "notify") && !g.Notify {
		return errors.New("an admin has not allowed notifications")
	}
	return nil
}

// AllowFolder says whether a folder trigger may watch a folder.
func (g Grants) AllowFolder(folder string) error {
	if !within(resolve(folder), slices.Concat(g.Read, g.Write)) {
		return fmt.Errorf("an admin has not allowed the folder %s", folder)
	}
	return nil
}

// SetGrants replaces what an account's agents may reach.
func (s *Store) SetGrants(ctx context.Context, name string, g Grants) error {
	if err := g.Check(); err != nil {
		return err
	}
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	return s.update(ctx, `UPDATE users SET grants = ? WHERE name = ?`, string(data), name)
}

// macTools act on this Mac's own apps, or read the owner's mail; the accounts package does not import
// the tools, so their names are kept here too (a test checks they match).
var macTools = []string{"reminders_add", "reminders_list", "calendar_add", "calendar_list", "calendar_update",
	"calendar_delete", "calendar_free", "notes_add", "mail_draft",
	"mail_send", "clipboard_copy", "open_link", "speak", "mail_list", "mail_read"}
