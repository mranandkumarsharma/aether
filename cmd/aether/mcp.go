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

	"aether/internal/api"
	"aether/internal/mcp"
)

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
