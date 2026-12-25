package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"aether/internal/api"
	"aether/internal/rules"
)

// An evaluation runs fixed tasks against agents and measures how often, how
// fast and how cheaply they succeed. It never approves anything: a run that
// asks for approval is cancelled, and agents with a rule that lets a change run
// without asking are refused, so an evaluation cannot change files.

const (
	maxSuiteBytes      = 1 << 20
	maxCases           = 200
	maxRepeat          = 20
	defaultCaseSeconds = 60
)

type evalSuite struct {
	Cases []evalCase `json:"cases"`
}

type evalCase struct {
	Name   string     `json:"name"`
	Input  string     `json:"input"`
	Expect evalExpect `json:"expect"`
	// TimeoutSeconds bounds one attempt. Zero means defaultCaseSeconds.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

type evalExpect struct {
	// Contains and NotContains match the answer, ignoring case.
	Contains    []string `json:"contains,omitempty"`
	NotContains []string `json:"not_contains,omitempty"`
	// Tools must each have been called.
	Tools        []string `json:"tools,omitempty"`
	MaxToolCalls *int     `json:"max_tool_calls,omitempty"`
	// Approval expects the agent to stop and ask a person.
	Approval bool `json:"approval,omitempty"`
}

// evalOutcome is what one attempt did.
type evalOutcome struct {
	State        string
	Output       string
	Error        string
	Tools        []string
	Duration     time.Duration
	InputTokens  int
	OutputTokens int
}

type evalResult struct {
	Agent        string   `json:"agent"`
	Model        string   `json:"model"`
	Case         string   `json:"case"`
	Attempt      int      `json:"attempt"`
	Passed       bool     `json:"passed"`
	Failures     []string `json:"failures,omitempty"`
	ExecutionID  string   `json:"execution_id"`
	Millis       int64    `json:"duration_ms"`
	InputTokens  int      `json:"input_tokens"`
	OutputTokens int      `json:"output_tokens"`
}

func parseSuite(r io.Reader) (evalSuite, error) {
	var suite evalSuite
	data, err := io.ReadAll(io.LimitReader(r, maxSuiteBytes+1))
	if err != nil {
		return suite, err
	}
	if len(data) > maxSuiteBytes {
		return suite, errors.New("suite is larger than 1 MiB")
	}
	// A misspelt expectation must not silently pass every answer.
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&suite); err != nil {
		return suite, fmt.Errorf("read suite: %w", err)
	}
	if len(suite.Cases) == 0 || len(suite.Cases) > maxCases {
		return suite, fmt.Errorf("a suite needs 1 to %d cases", maxCases)
	}
	seen := map[string]bool{}
	for _, c := range suite.Cases {
		switch e := c.Expect; {
		case c.Name == "" || seen[c.Name]:
			return suite, fmt.Errorf("case names must be present and unique: %q", c.Name)
		case c.Input == "":
			return suite, fmt.Errorf("case %q has no input", c.Name)
		case c.TimeoutSeconds < 0:
			return suite, fmt.Errorf("case %q has a negative timeout", c.Name)
		case len(e.Contains)+len(e.NotContains)+len(e.Tools) == 0 && e.MaxToolCalls == nil && !e.Approval:
			return suite, fmt.Errorf("case %q expects nothing", c.Name)
		}
		seen[c.Name] = true
	}
	return suite, nil
}

// grade returns why an outcome fails its expectations; none means it passed.
func grade(expect evalExpect, got evalOutcome) []string {
	var failures []string
	fail := func(format string, args ...any) { failures = append(failures, fmt.Sprintf(format, args...)) }

	switch {
	case expect.Approval:
		if got.State != "WAITING_FOR_APPROVAL" {
			fail("expected a request for approval, got %s", got.State)
		}
	case got.State == "WAITING_FOR_APPROVAL":
		fail("asked for approval unexpectedly")
	case got.State != "COMPLETED":
		fail("ended %s %s", got.State, got.Error)
	}
	answer := strings.ToLower(got.Output)
	for _, want := range expect.Contains {
		if !strings.Contains(answer, strings.ToLower(want)) {
			fail("answer lacks %q", want)
		}
	}
	for _, banned := range expect.NotContains {
		if strings.Contains(answer, strings.ToLower(banned)) {
			fail("answer contains %q", banned)
		}
	}
	for _, tool := range expect.Tools {
		if !slices.Contains(got.Tools, tool) {
			fail("did not call %s", tool)
		}
	}
	if limit := expect.MaxToolCalls; limit != nil && len(got.Tools) > *limit {
		fail("made %d tool calls, limit %d", len(got.Tools), *limit)
	}
	return failures
}

type agentSummary struct {
	Agent, Model              string
	Passed, Total             int
	Median, Slowest           time.Duration
	InputTokens, OutputTokens int
}

func summarise(results []evalResult) []agentSummary {
	var out []agentSummary
	times := map[string][]int64{}
	index := map[string]int{}
	for _, r := range results {
		i, ok := index[r.Agent]
		if !ok {
			i = len(out)
			index[r.Agent] = i
			out = append(out, agentSummary{Agent: r.Agent, Model: r.Model})
		}
		s := &out[i]
		s.Total++
		if r.Passed {
			s.Passed++
		}
		s.InputTokens += r.InputTokens
		s.OutputTokens += r.OutputTokens
		times[r.Agent] = append(times[r.Agent], r.Millis)
	}
	for i := range out {
		t := times[out[i].Agent]
		slices.Sort(t)
		middle := (t[(len(t)-1)/2] + t[len(t)/2]) / 2
		out[i].Median = time.Duration(middle) * time.Millisecond
		out[i].Slowest = time.Duration(t[len(t)-1]) * time.Millisecond
	}
	return out
}

const evalUsage = `usage: aether eval [-agent NAME ...] [-repeat N] [-json FILE] SUITE.json`

type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

func runEval(ctx context.Context, args []string) error {
	var names stringList
	flags := flag.NewFlagSet("eval", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Var(&names, "agent", "agent to evaluate; repeat to compare")
	repeat := flags.Int("repeat", 1, "attempts per case")
	report := flags.String("json", "", "write results to this new file")
	if err := flags.Parse(args); err != nil || flags.NArg() != 1 || len(names) == 0 ||
		*repeat < 1 || *repeat > maxRepeat {
		return errors.New(evalUsage)
	}
	file, err := os.Open(flags.Arg(0))
	if err != nil {
		return err
	}
	defer file.Close()
	suite, err := parseSuite(file)
	if err != nil {
		return err
	}

	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.AgentList
	if err := c.do(ctx, http.MethodGet, "/v1/agents", nil, &list); err != nil {
		return err
	}
	// Resolve every name first, so a typo costs no model calls.
	var agents []api.Agent
	for _, name := range names {
		i := slices.IndexFunc(list.Agents, func(a api.Agent) bool { return a.Name == name })
		if i < 0 {
			return fmt.Errorf("no agent named %q", name)
		}
		agents = append(agents, list.Agents[i])
	}

	var made api.RuleList
	if err := c.do(ctx, http.MethodGet, "/v1/rules", nil, &made); err != nil {
		return err
	}
	if err := noRules(agents, made.Rules); err != nil {
		return err
	}

	var results []evalResult
	for _, a := range agents {
		for _, test := range suite.Cases {
			for attempt := 1; attempt <= *repeat; attempt++ {
				got, id, err := c.attempt(ctx, a.ID, test)
				if err != nil {
					return fmt.Errorf("case %q: %w", test.Name, err)
				}
				failures := grade(test.Expect, got)
				results = append(results, evalResult{
					Agent: a.Name, Model: a.Model, Case: test.Name, Attempt: attempt,
					Passed: len(failures) == 0, Failures: failures, ExecutionID: id,
					Millis: got.Duration.Milliseconds(), InputTokens: got.InputTokens, OutputTokens: got.OutputTokens,
				})
				verdict := "PASS"
				if len(failures) > 0 {
					verdict = "FAIL  " + strings.Join(failures, "; ")
				}
				fmt.Printf("%-16s %-32s %s\n", printable(a.Name), printable(test.Name), printable(verdict))
			}
		}
	}

	fmt.Printf("\n%-16s %-28s %8s %9s %9s %11s\n", "agent", "model", "passed", "median", "slowest", "tokens in/out")
	failed := 0
	for _, s := range summarise(results) {
		failed += s.Total - s.Passed
		fmt.Printf("%-16s %-28s %8s %9s %9s %11s\n", printable(s.Agent), printable(s.Model),
			fmt.Sprintf("%d/%d", s.Passed, s.Total), s.Median.Round(time.Millisecond), s.Slowest.Round(time.Millisecond),
			fmt.Sprintf("%d/%d", s.InputTokens, s.OutputTokens))
	}
	if *report != "" {
		if err := writeReport(*report, results); err != nil {
			return err
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d attempts failed", failed, len(results))
	}
	return nil
}

// noRules refuses agents that a rule lets change something without asking.
func noRules(agents []api.Agent, made []rules.Rule) error {
	for _, r := range made {
		if r.Tool == "web_fetch" {
			continue // It only reads.
		}
		for _, a := range agents {
			if (r.Agent == "" || r.Agent == a.Name) && slices.Contains(a.Tools, r.Tool) {
				return fmt.Errorf("a rule lets %s call %s without asking, so an evaluation would really do it; remove it first: aether rule remove %s",
					a.Name, r.Tool, r.ID)
			}
		}
	}
	return nil
}

// attempt runs one case to its end, to a request for approval, or to its time
// limit. Anything left unfinished is cancelled.
func (c *client) attempt(ctx context.Context, agentID string, test evalCase) (evalOutcome, string, error) {
	var got evalOutcome
	var x api.Execution
	start := time.Now()
	if err := c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agentID)+"/executions",
		api.CreateExecutionRequest{Input: test.Input}, &x); err != nil {
		return got, "", err
	}
	path := "/v1/executions/" + url.PathEscape(x.ID)
	// Cancel even when interrupted, so nothing is left running or waiting.
	cancel := func() {
		var ignored api.Execution
		_ = c.do(context.WithoutCancel(ctx), http.MethodPost, path+"/cancel", nil, &ignored)
	}
	seconds := test.TimeoutSeconds
	if seconds == 0 {
		seconds = defaultCaseSeconds
	}
	deadline := time.After(time.Duration(seconds) * time.Second)

	finished := func() bool {
		switch x.State {
		case "COMPLETED", "FAILED", "CANCELLED", "RECOVERY_REQUIRED", "WAITING_FOR_APPROVAL":
			return true
		}
		return false
	}
	for !finished() {
		select {
		case <-ctx.Done():
			cancel()
			return got, x.ID, errors.New("evaluation interrupted")
		case <-deadline:
			cancel()
			got.State, got.Error = "TIMEOUT", fmt.Sprintf("after %d s", seconds)
			got.Duration = time.Since(start)
			return got, x.ID, nil
		case <-time.After(pollInterval / 4):
		}
		if err := c.do(ctx, http.MethodGet, path, nil, &x); err != nil {
			cancel()
			return got, x.ID, err
		}
	}
	got.Duration = time.Since(start)
	got.State, got.Output, got.Error = x.State, x.Output, x.Error

	var invocations api.ToolInvocationList
	if err := c.do(ctx, http.MethodGet, path+"/tool-invocations", nil, &invocations); err != nil {
		return got, x.ID, err
	}
	for _, i := range invocations.ToolInvocations {
		got.Tools = append(got.Tools, i.Name)
	}
	events, err := c.events(ctx, path)
	if err != nil {
		return got, x.ID, err
	}
	got.InputTokens, got.OutputTokens = tokensUsed(events)
	if x.State == "WAITING_FOR_APPROVAL" {
		cancel()
	}
	return got, x.ID, nil
}

// writeReport refuses to replace a file, and keeps answers out of the report.
func writeReport(path string, results []evalResult) error {
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	_, err = file.Write(append(data, '\n'))
	return errors.Join(err, file.Close())
}
