package main

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"golang.org/x/sys/unix"

	"aether/internal/api"
)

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

// readLine asks a question at the terminal and returns the line typed, as
// typed but for spaces at the ends; empty if none came.
func readLine(ctx context.Context, input *bufio.Reader, question string) string {
	// As in ask: what was typed before the question does not answer it.
	_, _ = input.Discard(input.Buffered())
	_ = unix.IoctlSetPointerInt(int(os.Stdin.Fd()), unix.TIOCFLUSH, 1)
	fmt.Fprint(os.Stderr, question)
	answer := make(chan string, 1)
	go func() {
		text, err := input.ReadString('\n')
		if err != nil {
			text = ""
		}
		answer <- strings.TrimSpace(text)
	}()
	select {
	case <-ctx.Done():
		return ""
	case text := <-answer:
		return text
	}
}
