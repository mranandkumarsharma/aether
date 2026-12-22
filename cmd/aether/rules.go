package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"

	"aether/internal/api"
)

// runRule lists, makes and removes the rules that let routine calls run
// without asking.
func runRule(ctx context.Context, args []string) error {
	const use = "usage: aether rule list | add TOOL [-agent NAME] [-site HOST] | remove RULE_ID"
	if len(args) == 0 {
		return errors.New(use)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		var list api.RuleList
		if err := c.do(ctx, http.MethodGet, "/v1/rules", nil, &list); err != nil {
			return err
		}
		if len(list.Rules) == 0 {
			fmt.Println("No rules: every call that needs approval asks.")
		}
		for _, r := range list.Rules {
			who := "any agent"
			if r.Agent != "" {
				who = printable(r.Agent)
			}
			site := ""
			if r.Host != "" {
				site = " on " + printable(r.Host)
			}
			fmt.Printf("%s  %s%s for %s, until %s, used %d times\n", r.ID, printable(r.Tool), site, who, r.Until.Local().Format("2 Jan 2006"), r.Uses)
		}
		return nil
	case "add":
		if len(args) < 2 {
			return errors.New(use)
		}
		req := api.RuleRequest{Tool: args[1]}
		flags := flag.NewFlagSet("rule add", flag.ContinueOnError)
		flags.StringVar(&req.Agent, "agent", "", "only for this agent")
		flags.StringVar(&req.Host, "site", "", "for web_fetch and open_link: the only site, such as github.com")
		if err := flags.Parse(args[2:]); err != nil {
			return err
		}
		var made struct {
			ID    string `json:"id"`
			Until string `json:"until"`
		}
		if err := c.do(ctx, http.MethodPost, "/v1/rules", req, &made); err != nil {
			return err
		}
		fmt.Printf("%s: %s now runs without asking for 30 days, unless the run has read text from outside.\n", made.ID, printable(req.Tool))
		return nil
	case "remove":
		if len(args) != 2 {
			return errors.New(use)
		}
		return c.do(ctx, http.MethodDelete, "/v1/rules/"+args[1], nil, nil)
	}
	return errors.New(use)
}
