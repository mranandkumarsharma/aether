package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"aether/internal/api"
)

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
	events, err := c.events(ctx, path)
	if err != nil {
		return err
	}

	fmt.Printf("execution %s\nstate     %s\n", x.ID, x.State)
	if x.Output != "" {
		fmt.Printf("output    %s\n", printable(x.Output))
	}
	if x.Error != "" {
		fmt.Printf("error     %s\n", printable(x.Error))
	}
	if in, out := tokensUsed(events); in+out > 0 {
		fmt.Printf("tokens    %d in, %d out\n", in, out)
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

// events returns every event of an execution, a page at a time.
func (c *client) events(ctx context.Context, path string) ([]api.Event, error) {
	var events []api.Event
	for after := int64(0); ; {
		var page api.EventList
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s/events?after=%d", path, after), nil, &page); err != nil {
			return nil, err
		}
		if len(page.Events) == 0 {
			return events, nil
		}
		events = append(events, page.Events...)
		after = page.Events[len(page.Events)-1].Sequence
	}
}

// tokensUsed adds up what the model reported for each of its answers.
func tokensUsed(events []api.Event) (input, output int) {
	for _, e := range events {
		var answer struct {
			Usage struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
			} `json:"usage"`
		}
		if e.Type == "model.responded" && json.Unmarshal(e.Payload, &answer) == nil {
			input, output = input+answer.Usage.Input, output+answer.Usage.Output
		}
	}
	return input, output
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
