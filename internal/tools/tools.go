// Package tools is the Tool Runtime: it owns the tool registry, argument
// validation, permission checks, timeouts, and output limits. Each kind of
// tool lives in a subpackage; see docs/modules.md.
package tools

import (
	"aether/internal/search"
	"aether/internal/tools/indexsearch"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/imap"
	"aether/internal/inference"
	"aether/internal/mcp"
	"aether/internal/text"
	"aether/internal/tools/clock"
	"aether/internal/tools/code"
	"aether/internal/tools/command"
	"aether/internal/tools/edit"
	"aether/internal/tools/files"
	"aether/internal/tools/fsguard"
	"aether/internal/tools/git"
	"aether/internal/tools/mac"
	"aether/internal/tools/mail"
	"aether/internal/tools/mcptool"
	"aether/internal/tools/notify"
	"aether/internal/tools/organize"
	"aether/internal/tools/python"
	"aether/internal/tools/recall"
	"aether/internal/tools/skills"
	"aether/internal/tools/toolkit"
	"aether/internal/tools/web"
)

type Runtime struct {
	tools []toolkit.Tool
	guard *fsguard.Guard
	pool  python.Pool
	// dialects is what has been learnt about MCP servers.
	dialects mcp.Dialects
	// sessions keeps MCP servers between the calls of one run.
	sessions mcptool.Sessions

	// Servers and Secret enable MCP tools. They, Web.HTTP, and Trash.Dir may
	// be changed only before use.
	Web     *web.Client
	Trash   *organize.Trash
	Servers mcptool.Servers
	Secret  func(ctx context.Context, item string) (string, error)
	// Ceiling, when set, limits every agent beyond its own definition, such
	// as to what an admin granted its account. It is asked when an agent is
	// registered and before every tool call, so that what is taken away stops
	// agents made before. May be set only before use.
	Ceiling func(a agent.Agent) error
	// Index is the account's search index, for search_index. May be set only
	// before use.
	Index *search.Index
	// Mac runs the programs of the Mac's apps' tools (Reminders, Calendar,
	// Notes, Mail). mac.System unless replaced, such as in tests, before use.
	Mac mac.Run
	// Report, when set, hears of every call Invoke is asked to make: refused
	// when the call broke a rule, else run, with the tool's error if any.
	// Arguments are not passed on: they may hold anything. May be set only
	// before use.
	Report func(a agent.Agent, tool string, refused bool, err error)
	// Inbox, when set, is the mail mail_list and mail_read read. Members'
	// agents are never granted those tools. May be set only before use.
	Inbox mail.Inbox
	// Phone, when set, sends a notification to the owner's phone, for notify
	// calls that ask for it. Only the owner's runtime has it. May be set only
	// before use.
	Phone func(ctx context.Context, title, message string) error
}

var _ execution.Tools = (*Runtime)(nil)

// New returns a runtime with the built-in tools. protected is Aether's data
// directory, which must exist.
func New(protected string, memory recall.Memory) (*Runtime, error) {
	guard, err := fsguard.New(protected)
	if err != nil {
		return nil, err
	}
	r := &Runtime{guard: guard, pool: python.NewPool(), Web: web.NewClient(), Trash: organize.NewTrash()}
	r.tools = slices.Concat(files.Tools(guard), edit.Tools(guard), recall.Tools(memory), git.Tools(guard),
		web.Tools(r.Web), command.Tools(guard), skills.Tools(), organize.Tools(guard, r.Trash), clock.Tools(),
		notify.Tools(notify.Desktop, func(ctx context.Context, title, message string) error {
			if r.Phone == nil {
				return notify.ErrNoPhone
			}
			return r.Phone(ctx, title, message)
		}), code.Tools(guard.Protected()), indexsearch.Tools(func() indexsearch.Finder {
			if r.Index == nil {
				return nil
			}
			return r.Index
		}),
		mac.Tools(func(ctx context.Context, program string, args ...string) (string, error) {
			return r.Mac(ctx, program, args...)
		}), mail.Tools(func() mail.Inbox { return r.Inbox }))
	r.Mac = mac.System
	return r, nil
}

func (r *Runtime) find(name string) (toolkit.Tool, bool) {
	for _, t := range r.tools {
		if t.Name == name {
			return t, true
		}
	}
	return toolkit.Tool{}, false
}

// Builtin reports whether a tool is one of Aether's own, not an MCP server's
// or an agent's own Python tool.
func (r *Runtime) Builtin(name string) bool { return r.builtin(name) }

func (r *Runtime) builtin(name string) bool {
	_, ok := r.find(name)
	return ok
}

// mcpClient reflects the current settings.
func (r *Runtime) mcpClient() *mcptool.Client {
	return &mcptool.Client{Servers: r.Servers, Secret: r.Secret, Slots: r.pool, Dialects: &r.dialects, Sessions: &r.sessions,
		Protected: r.guard.Protected()}
}

// lookup finds a tool among the built-ins and the agent's own.
func (r *Runtime) lookup(a agent.Agent, name string) (toolkit.Tool, bool) {
	if t, ok := r.find(name); ok {
		return t, true
	}
	for _, c := range a.Custom {
		if c.Name == name {
			return python.Tool(r.pool, c, r.guard.Protected()), true
		}
	}
	for _, g := range a.Options.MCP {
		if g.Name == name {
			return r.mcpClient().Tool(g), true
		}
	}
	return toolkit.Tool{}, false
}

// Prepare validates an agent's permissions and canonicalizes its paths.
func (r *Runtime) Prepare(a *agent.Agent) error {
	if err := python.Prepare(r.guard, a, r.builtin); err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
	}
	seen := make(map[string]bool)
	for _, name := range a.Tools {
		if _, ok := r.lookup(*a, name); !ok {
			return fmt.Errorf("%w: unknown tool %q", agent.ErrInvalid, name)
		}
		if seen[name] {
			return fmt.Errorf("%w: tool %q is listed twice", agent.ErrInvalid, name)
		}
		seen[name] = true
	}
	if err := r.prepareOptions(a); err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
	}
	readable, err := r.guard.AllowedRoots(a.AllowedPaths)
	if err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
	}
	writable, err := r.guard.AllowedRoots(a.WritePaths)
	if err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
	}
	// One folder name must never mean two places.
	for _, w := range writable {
		for _, p := range readable {
			if filepath.Base(w) == filepath.Base(p) && w != p {
				return fmt.Errorf("%w: two allowed paths are both named %q", agent.ErrInvalid, filepath.Base(w))
			}
		}
	}
	a.AllowedPaths, a.WritePaths = readable, writable
	if r.Ceiling != nil {
		if err := r.Ceiling(*a); err != nil {
			return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
		}
	}
	return nil
}

// Definitions describes the agent's permitted tools to a model.
func (r *Runtime) Definitions(a agent.Agent) []inference.ToolDefinition {
	var out []inference.ToolDefinition
	for _, name := range a.Tools {
		t, ok := r.lookup(a, name)
		if !ok {
			continue
		}
		properties := map[string]any{}
		required := []string{}
		for _, p := range t.Params {
			property := map[string]string{"type": p.Kind}
			if p.Description != "" {
				property["description"] = p.Description
			}
			properties[p.Name] = property
			if p.Required {
				required = append(required, p.Name)
			}
		}
		schema, err := json.Marshal(map[string]any{
			"type": "object", "properties": properties,
			"required": required, "additionalProperties": false,
		})
		if err != nil {
			continue // Unreachable: the schema holds only strings and slices.
		}
		if t.Schema != nil {
			schema = t.Schema
		}
		description := t.Description
		if t.Context != nil {
			description += t.Context(a)
		}
		if t.NeedsApproval(a) {
			// Otherwise models ask in their reply and never call the tool.
			description += " Call it directly; the user approves before anything happens."
		}
		out = append(out, inference.ToolDefinition{Name: t.Name, Description: description, Parameters: schema})
	}
	return out
}

func (r *Runtime) Info(a agent.Agent, name string) (string, bool, bool, bool) {
	t, ok := r.lookup(a, name)
	return t.Version, t.ReadOnly, ok && t.NeedsApproval(a), ok
}

func (r *Runtime) Guard(a agent.Agent, name, arguments string) (outside, quiet bool) {
	t, args, err := r.check(a, name, arguments)
	if err != nil {
		// Unknown or not valid: it may not run anyway, and is quiet only if
		// its tool is known to be.
		t, ok := r.lookup(a, name)
		return ok && t.Outside, false
	}
	return t.Outside, t.Quiet && (t.Loud == nil || !t.Loud(args))
}

func (r *Runtime) Permitted(a agent.Agent, name string) bool {
	_, ok := r.lookup(a, name)
	return ok && slices.Contains(a.Tools, name)
}

func (r *Runtime) Validate(a agent.Agent, name, raw string) error {
	t, ok := r.lookup(a, name)
	if !ok {
		return fmt.Errorf("unknown tool %q", name)
	}
	// A call the ceiling refuses is refused before anyone is asked to approve it.
	if r.Ceiling != nil {
		if err := r.Ceiling(a); err != nil {
			return fmt.Errorf("not allowed now: %w", err)
		}
	}
	_, err := parse(t, raw)
	return err
}

// parse checks model-supplied arguments against the tool's parameters.
func parse(t toolkit.Tool, raw string) (toolkit.Args, error) {
	if t.Validate != nil {
		return t.Validate(raw)
	}
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var values map[string]any
	if err := dec.Decode(&values); err != nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("arguments must be a single JSON object")
	}

	out := toolkit.Args{}
	for _, p := range t.Params {
		v := values[p.Name]
		delete(values, p.Name)
		switch v := v.(type) {
		case nil:
			if p.Required {
				return nil, fmt.Errorf("argument %q is required", p.Name)
			}
			continue
		case bool:
			if p.Kind == "boolean" {
				out[p.Name] = v
				continue
			}
		case string:
			if p.Kind == "string" {
				out[p.Name] = v
				continue
			}
		case json.Number:
			if n, err := v.Int64(); err == nil && p.Kind == "integer" {
				out[p.Name] = n
				continue
			}
			if n, err := v.Float64(); err == nil && p.Kind == "number" {
				out[p.Name] = n
				continue
			}
		}
		return nil, fmt.Errorf("argument %q must be of type %s", p.Name, p.Kind)
	}
	if len(values) > 0 {
		return nil, errors.New("unknown argument")
	}
	return out, nil
}

// check applies permission and argument rules to a call.
func (r *Runtime) check(a agent.Agent, name, raw string) (toolkit.Tool, toolkit.Args, error) {
	if !r.Permitted(a, name) {
		return toolkit.Tool{}, nil, errors.New("this agent is not allowed to use that tool")
	}
	if r.Ceiling != nil {
		if err := r.Ceiling(a); err != nil {
			return toolkit.Tool{}, nil, fmt.Errorf("not allowed now: %w", err)
		}
	}
	t, _ := r.lookup(a, name)
	args, err := parse(t, raw)
	return t, args, err
}

// Preview describes the change a call would make.
func (r *Runtime) Preview(ctx context.Context, a agent.Agent, name, raw string) (summary, precondition string, err error) {
	defer func() {
		if p := recover(); p != nil {
			summary, precondition, err = "", "", fmt.Errorf("the change could not be worked out: %v", p)
		}
	}()
	t, args, err := r.check(a, name, raw)
	if err != nil {
		return "", "", err
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if t.Preview == nil {
		// A tool that changes nothing asks only while its execution holds
		// text from outside; the approval is for exactly these arguments.
		summary := name + " " + raw
		return text.Reveal(summary), toolkit.Hash([]byte(summary)), nil
	}
	summary, precondition, err = t.Preview(a, args)
	// The one place summaries are made safe to read, for every tool.
	return text.Reveal(summary), precondition, err
}

// Invoke checks permission and arguments, then runs the tool within its time
// and output limits.
func (r *Runtime) Invoke(ctx context.Context, a agent.Agent, c execution.Call) (output string, err error) {
	refused := false
	if r.Report != nil {
		defer func() { r.Report(a, c.Name, refused, err) }()
	}
	t, args, err := r.check(a, c.Name, c.Arguments)
	if err != nil {
		refused = true
		return "", err
	}
	// Fail closed: an approved call carries the precondition it recorded.
	if t.NeedsApproval(a) && c.Precondition == "" {
		refused = true
		return "", errors.New("this call was not approved")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()
	type result struct {
		output string
		err    error
	}
	// A blocked filesystem call cannot be interrupted, so it is abandoned.
	done := make(chan result, 1)
	go func() {
		// A mistake in a tool ends its call, not Aether and every other run.
		defer func() {
			if p := recover(); p != nil {
				err := fmt.Errorf("the tool stopped on a mistake of its own: %v", p)
				if !t.ReadOnly {
					// What it had done by then is not known.
					err = fmt.Errorf("%w: %w", execution.ErrOutcomeUnknown, err)
				}
				done <- result{"", err}
			}
		}()
		output, err := t.Run(ctx, a, args, c)
		done <- result{output, err}
	}()
	select {
	case res := <-done:
		// A path that tries to leave the agent's folders is a rule broken, not a mishap.
		refused = errors.Is(res.err, fsguard.ErrOutside)
		return toolkit.Truncate(res.output, t.MaxOutput), res.err
	case <-ctx.Done():
		if !t.ReadOnly {
			// The abandoned goroutine may still make the change.
			return "", fmt.Errorf("%w: tool did not finish: %w", execution.ErrOutcomeUnknown, ctx.Err())
		}
		return "", fmt.Errorf("tool did not finish: %w", ctx.Err())
	}
}

// Observe helps a person reconcile an unknown outcome.
func (r *Runtime) Observe(a agent.Agent, name, raw string) string {
	t, args, err := r.check(a, name, raw)
	if err != nil || t.ReadOnly {
		return ""
	}
	if observed := organize.Observe(r.guard, a, name, args); observed != "" {
		return observed
	}
	return edit.Observe(r.guard, a, name, args)
}

// RecentMail gives the inbox's mail of the last two days, at most 30, newest
// first, for a mail trigger. Only an admin's account may ask: its caller checks.
func (r *Runtime) RecentMail(ctx context.Context, from, subject string) (imap.List, error) {
	if r.Inbox == nil {
		return imap.List{}, errors.New("this account has no mail to read")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return r.Inbox.List(ctx, imap.Query{From: from, Subject: subject, Days: 2, Limit: 30})
}

// Close stops the MCP servers being kept for runs.
func (r *Runtime) Close() { r.sessions.Close() }

// PrepareMCP turns "server/tool" references into pinned grants on the agent.
func (r *Runtime) PrepareMCP(ctx context.Context, a *agent.Agent, refs []string) error {
	return r.mcpClient().Grant(ctx, a, refs, r.builtin)
}

// ServerTools starts an MCP server and lists its tools.
func (r *Runtime) ServerTools(ctx context.Context, s mcp.Server) ([]mcp.Tool, error) {
	return r.mcpClient().ServerTools(ctx, s)
}

// CheckServer refuses a server that is given Aether's own data.
func (r *Runtime) CheckServer(s mcp.Server) error { return mcptool.CheckServer(r.guard, s) }

// CodeDirs are the folders whose contents steer or run as part of an agent. No
// agent may have write access to them: it could change what runs.
func CodeDirs(a agent.Agent) []string {
	out := command.CodeDirs(a)
	if a.Options.SkillsDir != "" {
		out = append(out, a.Options.SkillsDir)
	}
	for _, g := range a.Options.MCP {
		out = append(out, g.CodeDirs...)
	}
	return append(out, python.CodeDirs(a)...)
}

// CheckWriteAccess keeps every agent's write folders apart from every agent's
// tool code, a's own included. The others are every agent ever registered, even
// removed or replaced ones: a folder an agent could once write to may hold files
// it wrote, which must never be run.
func (r *Runtime) CheckWriteAccess(a agent.Agent, others []agent.Agent) error {
	if w, c, found := overlap(a.WritePaths, CodeDirs(a)); found {
		return fmt.Errorf("%w: write folder %q overlaps tool code in %q", agent.ErrInvalid, w, c)
	}
	for _, o := range others {
		who := describe(o, a, others)
		if w, c, found := overlap(a.WritePaths, CodeDirs(o)); found {
			return fmt.Errorf("%w: write folder %q overlaps tool code of %s, in %q", agent.ErrInvalid, w, who, c)
		}
		if w, c, found := overlap(o.WritePaths, CodeDirs(a)); found {
			return fmt.Errorf("%w: %s may write to %q, which overlaps tool code this agent would run (%q); "+
				"Aether never runs code from a folder an agent could write to, so use another folder",
				agent.ErrInvalid, who, w, c)
		}
	}
	return nil
}

// describe names an agent for a message. A version that is no longer current
// is stored under name~id.
func describe(o, registering agent.Agent, all []agent.Agent) string {
	switch {
	case !o.Retired:
		return fmt.Sprintf("the agent %q", o.Name)
	case o.Name == registering.Name:
		return "an earlier version of this agent"
	case slices.ContainsFunc(all, func(other agent.Agent) bool { return other.Name == o.Name && !other.Retired }):
		return fmt.Sprintf("an earlier version of the agent %q", o.Name)
	}
	return fmt.Sprintf("the removed agent %q", o.Name)
}

// overlap finds a write folder that holds, or lies inside, a code folder.
func overlap(writePaths, codeDirs []string) (write, code string, found bool) {
	for _, w := range writePaths {
		for _, c := range codeDirs {
			if fsguard.Within(c, w) || fsguard.Within(w, c) {
				return w, c, true
			}
		}
	}
	return "", "", false
}

// Overlaps returns an error if any write folder holds, or lies inside, code.
func Overlaps(writePaths, codeDirs []string) error {
	if w, c, found := overlap(writePaths, codeDirs); found {
		return fmt.Errorf("%w: write folder %q overlaps tool code in %q", agent.ErrInvalid, w, c)
	}
	return nil
}

// LookAt reads a web page for a workflow's watch, as the agent's web_fetch
// would: the agent must have that tool, and what an admin granted applies,
// checked at every look.
func (r *Runtime) LookAt(ctx context.Context, a agent.Agent, address string) (string, error) {
	if !slices.Contains(a.Tools, "web_fetch") {
		return "", fmt.Errorf("the agent %s may not read web pages", a.Name)
	}
	if r.Ceiling != nil {
		if err := r.Ceiling(a); err != nil {
			return "", err
		}
	}
	return r.Web.Look(ctx, a, address)
}
