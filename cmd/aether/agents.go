package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/api"
)

func createAgent(ctx context.Context, args []string) error {
	var req api.CreateAgentRequest
	flags := flag.NewFlagSet("agent create", flag.ContinueOnError)
	flags.StringVar(&req.Name, "name", "", "agent name")
	flags.StringVar(&req.Model, "model", "", "provider:model")
	flags.StringVar(&req.Instructions, "instructions", "", "system instructions")
	flags.Func("tools", "comma-separated tools the agent may use", func(v string) error {
		req.Tools = append(req.Tools, strings.Split(v, ",")...)
		return nil
	})
	flags.Func("allow", "directory the file tools may read (repeatable)", func(v string) error {
		// The daemon requires absolute paths; resolve against this shell.
		dir, err := filepath.Abs(v)
		req.AllowedPaths = append(req.AllowedPaths, dir)
		return err
	})
	flags.Func("allow-write", "directory the file-changing tools may use, with approval (repeatable)", func(v string) error {
		dir, err := filepath.Abs(v)
		req.WritePaths = append(req.WritePaths, dir)
		return err
	})
	flags.Func("mcp", "SERVER/TOOL the agent may use (repeatable)", func(v string) error {
		req.MCPTools = append(req.MCPTools, v)
		return nil
	})
	flags.Func("allow-host", "site web_fetch may read (repeatable)", func(v string) error {
		req.Hosts = append(req.Hosts, v)
		return nil
	})
	flags.Func("command", "NAME=\"program args\" that run_command may run (repeatable)", func(v string) error {
		name, line, ok := strings.Cut(v, "=")
		argv := strings.Fields(line)
		if !ok || len(argv) == 0 {
			return errors.New(`use NAME="program args"`)
		}
		// Resolved with this shell's PATH, which the daemon may not share.
		program, err := exec.LookPath(argv[0])
		if err != nil {
			return err
		}
		if argv[0], err = filepath.Abs(program); err != nil {
			return err
		}
		req.Commands = append(req.Commands, agent.Command{Name: name, Argv: argv})
		return nil
	})
	flags.Func("command-dir", "folder the commands run in", func(v string) (err error) {
		req.CommandDir, err = filepath.Abs(v)
		return err
	})
	flags.Func("skills", "folder of skill packs for load_skill", func(v string) (err error) {
		req.SkillsDir, err = filepath.Abs(v)
		return err
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if len(req.MCPTools) > 0 {
		c.http.Timeout = 2 * time.Minute // Servers are started to read their tools.
	}
	var a api.Agent
	if err := c.do(ctx, http.MethodPost, "/v1/agents", req, &a); err != nil {
		return err
	}
	fmt.Println(a.ID)
	return nil
}

func listAgents(ctx context.Context) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.AgentList
	if err := c.do(ctx, http.MethodGet, "/v1/agents", nil, &list); err != nil {
		return err
	}
	for _, a := range list.Agents {
		fmt.Printf("%s\t%s\t%s\n", a.ID, printable(a.Name), printable(a.Model))
	}
	return nil
}

func agentID(ctx context.Context, c *client, name string) (string, error) {
	var list api.AgentList
	if err := c.do(ctx, http.MethodGet, "/v1/agents", nil, &list); err != nil {
		return "", err
	}
	for _, a := range list.Agents {
		if a.Name == name {
			return a.ID, nil
		}
	}
	return "", fmt.Errorf("no agent named %q", name)
}

func removeAgent(ctx context.Context, name string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	id, err := agentID(ctx, c, name)
	if err != nil {
		return err
	}
	var out map[string]string
	return c.do(ctx, http.MethodDelete, "/v1/agents/"+url.PathEscape(id), nil, &out)
}

func listMemories(ctx context.Context, name string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	id, err := agentID(ctx, c, name)
	if err != nil {
		return err
	}
	var list api.MemoryList
	if err := c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(id)+"/memories", nil, &list); err != nil {
		return err
	}
	for _, m := range list.Memories {
		fmt.Printf("%s  %s  %s\n", m.ID, m.CreatedAt.Local().Format("01-02 15:04"), printable(m.Text))
	}
	return nil
}

func forgetMemory(ctx context.Context, id string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var out map[string]string
	return c.do(ctx, http.MethodDelete, "/v1/memories/"+url.PathEscape(id), nil, &out)
}
