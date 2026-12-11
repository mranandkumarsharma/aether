package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strings"

	"aether/internal/api"
)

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
