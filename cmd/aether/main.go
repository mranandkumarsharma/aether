// Command aether is the CLI client for the Aether daemon.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sys/unix"

	"aether/internal/agent"
	"aether/internal/api"
	"aether/internal/config"
	"aether/internal/mcp"
	"aether/internal/security"
)

const usage = `usage:
  aether agent create -name NAME -model PROVIDER:MODEL [-instructions TEXT]
                      [-tools list_files,read_file,search_files,write_file]
                      [-allow DIR ...] [-allow-write DIR ...] [-allow-host HOST ...]
                      [-command NAME="PROG ARGS" -command-dir DIR] [-skills DIR]
                      [-mcp SERVER/TOOL ...]
  aether agent list
  aether agent remove NAME
  aether run AGENT_NAME INPUT
  aether ui [-print] [-admin]
  aether mcp add NAME [-read-only TOOL] [-secret VAR=KEYCHAIN_ITEM] -- PROGRAM ARGS...
  aether mcp list
  aether mcp tools NAME
  aether mcp remove NAME
  aether workflow add FILE.json
  aether workflow run WORKFLOW_NAME INPUT
  aether workflow approve|deny RUN_ID STEP_ID
  aether memory list AGENT_NAME
  aether memory forget MEMORY_ID
  aether execution list
  aether execution inspect EXECUTION_ID
  aether execution watch EXECUTION_ID
  aether execution cancel EXECUTION_ID
  aether approval list EXECUTION_ID
  aether approval approve APPROVAL_ID
  aether approval deny APPROVAL_ID
  aether tool resolve INVOCATION_ID succeeded|failed`

const (
	requestTimeout   = 10 * time.Second
	pollInterval     = 200 * time.Millisecond
	maxResponseBytes = 16 << 20
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "aether:", printable(err.Error()))
		os.Exit(1)
	}
}

type client struct {
	base  string
	token string
	http  *http.Client
}

func newClient() (*client, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	if err := security.CheckPrivate(cfg.Home); err != nil {
		return nil, fmt.Errorf("%w (has aetherd been started?)", err)
	}
	token, err := security.ReadToken(cfg.TokenFile())
	if err != nil {
		return nil, fmt.Errorf("%w (has aetherd been started?)", err)
	}
	socket := cfg.Socket()
	return &client{
		// The host is a placeholder; every connection goes to the socket.
		base:  "http://aether",
		token: token,
		http: &http.Client{
			Timeout: requestTimeout,
			Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			}},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (c *client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")

	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("contact daemon: %w", err)
	}
	defer res.Body.Close()
	data := io.LimitReader(res.Body, maxResponseBytes)
	if res.StatusCode >= 300 {
		var apiErr api.Error
		if err := json.NewDecoder(data).Decode(&apiErr); err != nil || apiErr.Error.Message == "" {
			return fmt.Errorf("daemon returned %s", res.Status)
		}
		return errors.New(apiErr.Error.Message)
	}
	if err := json.NewDecoder(data).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func run(ctx context.Context, args []string) error {
	command := strings.Join(args[:min(len(args), 2)], " ")
	switch {
	case command == "mcp add" && len(args) > 3:
		return addServer(ctx, args[2], args[3:])
	case command == "mcp list" && len(args) == 2:
		return listServers(ctx)
	case command == "mcp tools" && len(args) == 3:
		return listServerTools(ctx, args[2])
	case command == "mcp remove" && len(args) == 3:
		return removeServer(ctx, args[2])
	case command == "workflow add" && len(args) == 3:
		return addWorkflow(ctx, args[2])
	case command == "workflow run" && len(args) == 4:
		return runWorkflow(ctx, args[2], args[3])
	case (command == "workflow approve" || command == "workflow deny") && len(args) == 4:
		return decideStep(ctx, args[2], args[3], args[1])
	case len(args) >= 1 && args[0] == "ui":
		return openDashboard(ctx, args[1:])
	case command == "agent create":
		return createAgent(ctx, args[2:])
	case command == "agent remove" && len(args) == 3:
		return removeAgent(ctx, args[2])
	case command == "agent list" && len(args) == 2:
		return listAgents(ctx)
	case len(args) == 3 && args[0] == "run":
		return runAgent(ctx, args[1], args[2])
	case command == "memory list" && len(args) == 3:
		return listMemories(ctx, args[2])
	case command == "memory forget" && len(args) == 3:
		return forgetMemory(ctx, args[2])
	case command == "execution list" && len(args) == 2:
		return listExecutions(ctx)
	case command == "execution inspect" && len(args) == 3:
		return inspect(ctx, args[2])
	case command == "execution watch" && len(args) == 3:
		return watch(ctx, args[2])
	case command == "approval list" && len(args) == 3:
		return listApprovals(ctx, args[2])
	case (command == "approval approve" || command == "approval deny") && len(args) == 3:
		return decide(ctx, args[2], args[1])
	case command == "tool resolve" && len(args) == 4:
		return resolve(ctx, args[2], args[3])
	case command == "execution cancel" && len(args) == 3:
		return cancelExecution(ctx, args[2])
	}
	return errors.New(usage)
}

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
	flags.Func("allow-write", "directory write_file may change, with approval (repeatable)", func(v string) error {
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

func runAgent(ctx context.Context, name, input string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.AgentList
	if err := c.do(ctx, http.MethodGet, "/v1/agents", nil, &list); err != nil {
		return err
	}
	var agentID string
	for _, a := range list.Agents {
		if a.Name == name {
			agentID = a.ID
		}
	}
	if agentID == "" {
		return fmt.Errorf("no agent named %q", name)
	}

	var x api.Execution
	path := "/v1/agents/" + url.PathEscape(agentID) + "/executions"
	if err := c.do(ctx, http.MethodPost, path, api.CreateExecutionRequest{Input: input}, &x); err != nil {
		return err
	}
	// Printed first so the execution can be found if waiting is interrupted.
	fmt.Fprintln(os.Stderr, "execution", x.ID)

	path = "/v1/executions/" + url.PathEscape(x.ID)
	var terminal *bufio.Reader
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		terminal = bufio.NewReader(os.Stdin)
	}
	for {
		switch x.State {
		case "COMPLETED":
			fmt.Println(printable(x.Output))
			return nil
		case "FAILED", "CANCELLED":
			return fmt.Errorf("execution %s: %s %s", x.ID, x.State, x.Error)
		case "RECOVERY_REQUIRED":
			return fmt.Errorf("execution %s needs you to check what happened; run: aether execution inspect %s", x.ID, x.ID)
		case "WAITING_FOR_APPROVAL":
			if err := c.askApproval(ctx, x.ID, terminal); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stopped waiting; execution %s was not cancelled", x.ID)
		case <-time.After(pollInterval):
		}
		if err := c.do(ctx, http.MethodGet, path, nil, &x); err != nil {
			return fmt.Errorf("check execution %s: %w", x.ID, err)
		}
	}
}

func addServer(ctx context.Context, name string, args []string) error {
	server := mcp.Server{Name: name}
	flags := flag.NewFlagSet("mcp add", flag.ContinueOnError)
	flags.Func("read-only", "tool that changes nothing and needs no approval (repeatable)", func(v string) error {
		server.ReadOnly = append(server.ReadOnly, v)
		return nil
	})
	flags.Func("secret", "VAR=KEYCHAIN_ITEM to give the server (repeatable)", func(v string) error {
		variable, item, ok := strings.Cut(v, "=")
		if !ok {
			return errors.New("use VAR=KEYCHAIN_ITEM")
		}
		if server.Secrets == nil {
			server.Secrets = map[string]string{}
		}
		server.Secrets[variable] = item
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	argv := flags.Args()
	if len(argv) == 0 {
		return errors.New("give the server's program after --")
	}
	// Resolved with this shell's PATH, which the daemon may not share.
	program, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	if argv[0], err = filepath.Abs(program); err != nil {
		return err
	}
	server.Argv = argv
	c, err := newClient()
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPut, "/v1/mcp/servers", server, &server)
}

func listServers(ctx context.Context) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.MCPServerList
	if err := c.do(ctx, http.MethodGet, "/v1/mcp/servers", nil, &list); err != nil {
		return err
	}
	for _, s := range list.Servers {
		fmt.Printf("%s\t%s\n", printable(s.Name), printable(strings.Join(s.Argv, " ")))
	}
	return nil
}

func listServerTools(ctx context.Context, name string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	c.http.Timeout = 2 * time.Minute // The server has to start first.
	var list api.MCPToolList
	if err := c.do(ctx, http.MethodGet, "/v1/mcp/servers/"+url.PathEscape(name)+"/tools", nil, &list); err != nil {
		return err
	}
	for _, t := range list.Tools {
		approval := "needs approval"
		if t.ReadOnly {
			approval = "read-only"
		}
		// In full, since the model receives all of it.
		description := strings.Join(strings.Fields(t.Description), " ")
		fmt.Printf("%s/%-28s %-15s %s\n", printable(name), printable(t.Name), approval, printable(description))
	}
	return nil
}

func removeServer(ctx context.Context, name string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var out map[string]string
	return c.do(ctx, http.MethodDelete, "/v1/mcp/servers/"+url.PathEscape(name), nil, &out)
}

func addWorkflow(ctx context.Context, file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var req api.PutWorkflowRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return fmt.Errorf("read %s: %w", file, err)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var d api.Workflow
	if err := c.do(ctx, http.MethodPut, "/v1/workflows", req, &d); err != nil {
		return err
	}
	fmt.Printf("%s version %d\n", printable(d.Name), d.Version)
	return nil
}

func decideStep(ctx context.Context, runID, step, decision string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var run api.WorkflowRun
	path := "/v1/workflow-runs/" + url.PathEscape(runID) + "/decision"
	return c.do(ctx, http.MethodPost, path, api.StepDecisionRequest{Step: step, Decision: decision}, &run)
}

func runWorkflow(ctx context.Context, name, input string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.WorkflowList
	if err := c.do(ctx, http.MethodGet, "/v1/workflows", nil, &list); err != nil {
		return err
	}
	var workflowID string
	for _, d := range list.Workflows {
		if d.Name == name {
			workflowID = d.ID
		}
	}
	if workflowID == "" {
		return fmt.Errorf("no workflow named %q", name)
	}
	var run api.WorkflowRun
	path := "/v1/workflows/" + url.PathEscape(workflowID) + "/runs"
	if err := c.do(ctx, http.MethodPost, path, api.CreateExecutionRequest{Input: input}, &run); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "run", run.ID)

	var terminal *bufio.Reader
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		terminal = bufio.NewReader(os.Stdin)
	}
	path = "/v1/workflow-runs/" + url.PathEscape(run.ID)
	reported := make(map[string]bool)
	for {
		if err := c.do(ctx, http.MethodGet, path, nil, &run); err != nil {
			return err
		}
		var last string
		for _, step := range run.Steps {
			switch {
			case step.State == "DONE":
				if step.Type == "agent" {
					last = step.Output
				}
				if !reported[step.ID] {
					reported[step.ID] = true
					fmt.Fprintln(os.Stderr, "done:", printable(step.ID))
				}
			case step.ExecutionState == "WAITING_FOR_APPROVAL":
				if err := c.askApproval(ctx, step.ExecutionID, terminal); err != nil {
					return err
				}
			case step.ExecutionState == "RECOVERY_REQUIRED":
				return fmt.Errorf("step %s needs you to check what happened: aether execution inspect %s", step.ID, step.ExecutionID)
			case step.State == "WAITING_FOR_APPROVAL":
				if err := c.askStep(ctx, run.ID, step, terminal); err != nil {
					return err
				}
			}
		}
		switch run.State {
		case "COMPLETED":
			fmt.Println(printable(last))
			return nil
		case "FAILED", "CANCELLED":
			return fmt.Errorf("run %s: %s %s", run.ID, run.State, run.Error)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stopped waiting; run %s was not cancelled", run.ID)
		case <-time.After(pollInterval):
		}
	}
}

func (c *client) askStep(ctx context.Context, runID string, step api.WorkflowStep, input *bufio.Reader) error {
	fmt.Fprintf(os.Stderr, "\n--- step %s wants approval ---\n%s\n---\n", printable(step.ID), printable(step.Prompt))
	decision := ""
	if input != nil {
		decision = ask(ctx, input, "Continue? [y/n] ")
	}
	if decision == "" {
		return fmt.Errorf("left waiting. Decide with: aether workflow approve %s %s (or deny)", runID, step.ID)
	}
	var run api.WorkflowRun
	return c.do(ctx, http.MethodPost, "/v1/workflow-runs/"+url.PathEscape(runID)+"/decision",
		api.StepDecisionRequest{Step: step.ID, Decision: decision}, &run)
}

// ask returns "approve", "deny", or "" if there was no clear answer.
func ask(ctx context.Context, input *bufio.Reader, question string) string {
	// Anything typed before the question was shown does not answer it.
	_, _ = input.Discard(input.Buffered())
	_ = unix.IoctlSetPointerInt(int(os.Stdin.Fd()), unix.TIOCFLUSH, 1) // 1 is the input queue.
	fmt.Fprint(os.Stderr, question)
	answer := make(chan string, 1)
	go func() {
		text, err := input.ReadString('\n')
		if err != nil {
			text = ""
		}
		answer <- strings.ToLower(strings.TrimSpace(text))
	}()
	select {
	case <-ctx.Done():
		return ""
	case text := <-answer:
		switch text {
		case "y", "yes":
			return "approve"
		case "n", "no":
			return "deny"
		}
		return ""
	}
}

// openDashboard signs a browser in with a single-use code. The installation
// token never reaches the browser.
func openDashboard(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("ui", flag.ContinueOnError)
	printOnly := flags.Bool("print", false, "print the address instead of opening a browser")
	admin := flags.Bool("admin", false, "allow the page to create agents, workflows, and MCP servers")
	if err := flags.Parse(args); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var code api.UICode
	if err := c.do(ctx, http.MethodPost, "/v1/ui/codes", api.UICodeRequest{Admin: *admin}, &code); err != nil {
		return err
	}
	if !dashboardURL.MatchString(code.URL) {
		return errors.New("the daemon returned an unexpected address")
	}
	if !*printOnly {
		// Passed on stdin: other users can read command-line arguments.
		open := exec.CommandContext(ctx, "/usr/bin/osascript")
		open.Stdin = strings.NewReader(`open location "` + code.URL + `"`)
		if err := open.Run(); err == nil {
			fmt.Println("Dashboard opened in your browser.")
			return nil
		}
	}
	fmt.Println("Open within one minute:", code.URL)
	return nil
}

var dashboardURL = regexp.MustCompile(`^http://[0-9a-f.:\[\]]+/ui/#code=[0-9a-f]+$`)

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

func listExecutions(ctx context.Context) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.ExecutionList
	if err := c.do(ctx, http.MethodGet, "/v1/executions", nil, &list); err != nil {
		return err
	}
	for _, x := range list.Executions {
		input, _, _ := strings.Cut(x.Input, "\n")
		if r := []rune(input); len(r) > 60 {
			input = string(r[:60]) + "..."
		}
		fmt.Printf("%s  %s  %-20s %s\n", x.ID, x.CreatedAt.Local().Format("01-02 15:04"), printable(x.State), printable(input))
	}
	return nil
}

func (c *client) approvals(ctx context.Context, executionID string) ([]api.Approval, error) {
	var list api.ApprovalList
	err := c.do(ctx, http.MethodGet, "/v1/executions/"+url.PathEscape(executionID)+"/approvals", nil, &list)
	return list.Approvals, err
}

func printApproval(a api.Approval) {
	fmt.Fprintf(os.Stderr, "\n--- %s wants approval (%s) ---\n%s\n---\n",
		printable(a.ToolName), a.ID, printable(a.Summary))
}

func (c *client) decide(ctx context.Context, approvalID, decision string) error {
	var a api.Approval
	return c.do(ctx, http.MethodPost, "/v1/approvals/"+url.PathEscape(approvalID)+"/decision",
		api.DecisionRequest{Decision: decision}, &a)
}

// askApproval shows each pending change and asks about it. Only an explicit
// answer decides anything; otherwise the request stays pending. input is nil
// when there is no terminal to ask.
func (c *client) askApproval(ctx context.Context, executionID string, input *bufio.Reader) error {
	approvals, err := c.approvals(ctx, executionID)
	if err != nil {
		return err
	}
	for _, a := range approvals {
		if a.State != "PENDING" {
			continue
		}
		printApproval(a)
		undecided := fmt.Errorf("left waiting. Decide with: aether approval approve %s (or deny)", a.ID)
		if input == nil {
			return undecided
		}
		decision := ask(ctx, input, "Approve this change? [y/n] ")
		if decision == "" {
			return undecided
		}
		return c.decide(ctx, a.ID, decision)
	}
	return nil
}

func listApprovals(ctx context.Context, executionID string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	approvals, err := c.approvals(ctx, executionID)
	if err != nil {
		return err
	}
	for _, a := range approvals {
		printApproval(a)
		fmt.Println(a.ID, a.State)
	}
	return nil
}

func decide(ctx context.Context, approvalID, decision string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	return c.decide(ctx, approvalID, decision)
}

func resolve(ctx context.Context, invocationID, outcome string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var i api.ToolInvocation
	path := "/v1/tool-invocations/" + url.PathEscape(invocationID) + "/reconcile"
	if err := c.do(ctx, http.MethodPost, path, api.ReconcileRequest{Outcome: outcome}, &i); err != nil {
		return err
	}
	fmt.Println(i.State)
	return nil
}

func inspect(ctx context.Context, executionID string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	path := "/v1/executions/" + url.PathEscape(executionID)
	var x api.Execution
	if err := c.do(ctx, http.MethodGet, path, nil, &x); err != nil {
		return err
	}
	var events []api.Event
	for after := int64(0); ; {
		var page api.EventList
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s/events?after=%d", path, after), nil, &page); err != nil {
			return err
		}
		if len(page.Events) == 0 {
			break
		}
		events = append(events, page.Events...)
		after = page.Events[len(page.Events)-1].Sequence
	}

	fmt.Printf("execution %s\nstate     %s\n", x.ID, x.State)
	if x.Output != "" {
		fmt.Printf("output    %s\n", printable(x.Output))
	}
	if x.Error != "" {
		fmt.Printf("error     %s\n", printable(x.Error))
	}
	var invocations api.ToolInvocationList
	if err := c.do(ctx, http.MethodGet, path+"/tool-invocations", nil, &invocations); err != nil {
		return err
	}
	if len(invocations.ToolInvocations) > 0 {
		fmt.Println("tool calls")
		for _, i := range invocations.ToolInvocations {
			result := fmt.Sprintf("%d bytes", len(i.Output))
			if i.Error != "" {
				result = i.Error
			}
			fmt.Printf("  %-10s %s %s  (%s)\n", i.State, printable(i.Name), printable(i.Arguments), printable(result))
			if i.State == "UNKNOWN" {
				fmt.Printf("             check: %s\n             then:  aether tool resolve %s succeeded|failed\n",
					printable(i.Observation), i.ID)
			}
		}
	}
	fmt.Println("events")
	for _, e := range events {
		fmt.Printf("  %3d  %s  %-28s %s\n", e.Sequence,
			e.CreatedAt.Local().Format("15:04:05.000"), e.Type, printable(string(e.Payload)))
	}
	return nil
}

// watch prints events as they happen, until the execution stops advancing.
func watch(ctx context.Context, executionID string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.base+"/v1/executions/"+url.PathEscape(executionID)+"/events", nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "text/event-stream")
	// A stream has no overall timeout; interrupting the command ends it.
	c.http.Timeout = 0
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("contact daemon: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("daemon returned %s", res.Status)
	}

	lines := bufio.NewScanner(res.Body)
	lines.Buffer(nil, maxResponseBytes)
	var event string
	for lines.Scan() {
		name, value, _ := strings.Cut(lines.Text(), ": ")
		switch {
		case name == "event":
			event = value
		case name == "data" && event == "end":
			fmt.Println("end", printable(value))
			return nil
		case name == "data":
			var e api.Event
			if err := json.Unmarshal([]byte(value), &e); err != nil {
				return fmt.Errorf("decode event: %w", err)
			}
			fmt.Printf("%3d  %-28s %s\n", e.Sequence, printable(e.Type), printable(string(e.Payload)))
		}
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("read events: %w", err)
	}
	return errors.New("the daemon closed the stream before the execution ended")
}

func cancelExecution(ctx context.Context, executionID string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var x api.Execution
	path := "/v1/executions/" + url.PathEscape(executionID) + "/cancel"
	if err := c.do(ctx, http.MethodPost, path, nil, &x); err != nil {
		return err
	}
	fmt.Println(x.State)
	return nil
}

// printable removes control characters, so that untrusted text such as model
// output cannot send escape sequences to the terminal, and shows characters
// that would reorder it.
func printable(s string) string {
	var out strings.Builder
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Bidi_Control, r), r >= 0xE0000 && r <= 0xE0FFF:
			fmt.Fprintf(&out, `\u{%04X}`, r)
		case unicode.IsControl(r) && r != '\n' && r != '\t':
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}
