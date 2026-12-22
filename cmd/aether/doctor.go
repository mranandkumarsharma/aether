package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"aether/internal/api"
	"aether/internal/config"
	"aether/internal/mcp"
	"aether/internal/security"
)

// A finding of aether doctor: what was looked at, and, when something is
// wrong, what to do about it in plain words.
type finding struct {
	ok   bool
	what string
	fix  string
}

// doctor checks what Aether needs, says in plain words what is wrong and how
// to fix it, and fails when anything is. It never prints a key.
func doctor(ctx context.Context, out io.Writer) error {
	var found []finding
	add := func(ok bool, what, fix string) { found = append(found, finding{ok, what, fix}) }
	defer func() {
		for _, f := range found {
			mark := "ok  "
			if !f.ok {
				mark = "FIX "
			}
			fmt.Fprintf(out, "%s %s\n", mark, f.what)
			if !f.ok && f.fix != "" {
				fmt.Fprintf(out, "     %s\n", f.fix)
			}
		}
	}()

	cfg, err := config.Load()
	if err != nil {
		add(false, "Settings could not be read: "+err.Error(), "Check AETHER_HOME and AETHER_ADDR.")
		return problems(found)
	}
	if err := security.CheckPrivate(cfg.Home); err != nil {
		add(false, "Data folder "+cfg.Home+": "+err.Error(),
			"Start Aether once with ./scripts/start.sh; it makes the folder, readable only by you (chmod 700).")
		return problems(found)
	}
	add(true, "Data folder "+cfg.Home+" is private to you", "")

	c, err := newClient()
	if err == nil {
		err = c.do(ctx, http.MethodGet, "/v1/stats", nil, nil)
	}
	if err != nil {
		add(false, "Aether is not answering: "+firstLine(err.Error()),
			"Start it with ./scripts/start.sh, or aether service install to keep it running.")
		// Without the daemon, the keys can still be looked at here.
		for _, k := range [][3]string{{"Groq", "GROQ_API_KEY", "aether-groq"}, {"Gemini", "GEMINI_API_KEY", "aether-gemini"}} {
			if _, err := security.ProviderKey(k[1], k[2])(ctx); err != nil {
				add(false, k[0]+" has no key", `Add one: security add-generic-password -a "$USER" -s `+k[2]+` -w`)
			} else {
				add(true, k[0]+" has a key", "")
			}
		}
		return problems(found)
	}
	add(true, "Aether is running and its database answers", "")
	if running := daemonVersion(ctx, c); running != config.Version() {
		add(false, "The Aether running is "+running+", but this aether is "+config.Version(),
			"Restart it to use this build: stop it, then ./scripts/start.sh, or aether service install again.")
	}

	var models api.ModelList
	if err := c.do(ctx, http.MethodGet, "/v1/models", nil, &models); err != nil {
		add(false, "The models could not be read: "+firstLine(err.Error()), "")
	} else {
		ready := 0
		for _, m := range models.Models {
			if m.Ready {
				ready++
			}
		}
		if ready == 0 {
			hint := "Add a Groq key: security add-generic-password -a \"$USER\" -s aether-groq -w"
			for _, m := range models.Models {
				if m.Hint != "" {
					hint = m.Hint
					break
				}
			}
			add(false, "No model can be used: no provider has a key", hint+" Then restart Aether.")
		} else {
			add(true, map[bool]string{true: "1 model can be used", false: fmt.Sprintf("%d models can be used", ready)}[ready == 1], "")
		}
		// A model on this Mac is optional: say what there is, never ask for it.
		var local []string
		for _, m := range models.Models {
			if strings.HasPrefix(m.ID, "local:") {
				local = append(local, strings.TrimPrefix(m.ID, "local:"))
			}
		}
		if len(local) > 0 {
			add(true, "Models on this Mac: "+strings.Join(local, ", "), "")
		} else {
			add(true, "No model server on this Mac (optional): install Ollama and pull a model to use one", "")
		}
	}

	var agents api.AgentList
	if err := c.do(ctx, http.MethodGet, "/v1/agents", nil, &agents); err != nil {
		add(false, "The agents could not be read: "+firstLine(err.Error()), "")
	}
	for _, a := range agents.Agents {
		found = append(found, checkAgent(a)...)
	}

	var servers api.MCPServerList
	if err := c.do(ctx, http.MethodGet, "/v1/mcp/servers", nil, &servers); err == nil {
		for _, s := range servers.Servers {
			found = append(found, checkServer(s))
		}
	}
	return problems(found)
}

// checkAgent looks at the folders and files an agent's tools use.
func checkAgent(a api.Agent) []finding {
	var out []finding
	bad := func(what, fix string) { out = append(out, finding{false, "Agent " + a.Name + ": " + what, fix}) }
	folder := func(kind, path string) {
		info, err := os.Stat(path)
		switch {
		case err != nil:
			bad(kind+" "+path+" is missing", "Make the folder, or edit the agent to use one that exists.")
		case !info.IsDir():
			bad(kind+" "+path+" is not a folder", "Edit the agent to name a folder.")
		}
	}
	for _, p := range a.AllowedPaths {
		folder("the folder it reads,", p)
	}
	for _, p := range a.WritePaths {
		folder("the folder it changes,", p)
	}
	if a.SkillsDir != "" {
		folder("its skills folder,", a.SkillsDir)
	}
	if a.CommandDir != "" {
		folder("the folder its commands run in,", a.CommandDir)
	}
	for _, cmd := range a.Commands {
		if len(cmd.Argv) == 0 {
			continue
		}
		if _, err := exec.LookPath(cmd.Argv[0]); err != nil {
			bad("the command "+cmd.Name+" needs "+cmd.Argv[0]+", which cannot be found", "Install it, or give its full path.")
		}
	}
	for _, t := range a.PythonTools {
		if t.Python != "" {
			if _, err := exec.LookPath(t.Python); err != nil {
				bad("the Python tool "+t.Name+" needs "+t.Python+", which cannot be found", "Install Python, or register the tool again with a Python that exists.")
			}
		}
		if t.SDKPath != "" {
			if _, err := os.Stat(t.SDKPath); err != nil {
				bad("the Python tool "+t.Name+" needs the SDK at "+t.SDKPath+", which is missing", "Register the tool again from its script.")
			}
		}
	}
	if len(out) == 0 {
		out = append(out, finding{true, "Agent " + a.Name + ": its folders and tools are in place", ""})
	}
	return out
}

// checkServer looks for the program an MCP server is started with.
func checkServer(s mcp.Server) finding {
	if len(s.Argv) == 0 {
		return finding{false, "MCP server " + s.Name + " has no program", "Remove it and add it again: aether mcp add NAME -- PROGRAM ARGS..."}
	}
	program := s.Argv[0]
	if filepath.IsAbs(program) {
		if _, err := os.Stat(program); err != nil {
			return finding{false, "MCP server " + s.Name + ": " + program + " is missing", "Install it, or add the server again with a program that exists."}
		}
	} else if _, err := exec.LookPath(program); err != nil {
		return finding{false, "MCP server " + s.Name + ": " + program + " cannot be found", "Install it (for npx, install Node; for uvx, install uv), or give its full path."}
	}
	return finding{true, "MCP server " + s.Name + ": " + program + " is there", ""}
}

func problems(found []finding) error {
	n := 0
	for _, f := range found {
		if !f.ok {
			n++
		}
	}
	switch n {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("1 thing to fix")
	}
	return fmt.Errorf("%d things to fix", n)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// daemonVersion is the running daemon's build, or "an older build" if it does
// not say.
func daemonVersion(ctx context.Context, c *client) string {
	var v struct {
		Version string `json:"version"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/version", nil, &v); err != nil || v.Version == "" {
		return "an older build"
	}
	return v.Version
}

// printVersion prints this program's build, and the running daemon's.
func printVersion(ctx context.Context) error {
	fmt.Println("aether", config.Version())
	if c, err := newClient(); err == nil && c.do(ctx, http.MethodGet, "/v1/stats", nil, nil) == nil {
		fmt.Println("aetherd (running)", daemonVersion(ctx, c))
	}
	return nil
}
