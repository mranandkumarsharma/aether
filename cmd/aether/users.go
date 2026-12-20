package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"golang.org/x/sys/unix"

	"aether/internal/api"
)

// runUser manages the accounts that may sign in to the page. The CLI is the
// owner, so it may do everything an admin may.
func runUser(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch verb, rest := args[0], args[1:]; verb {
	case "list":
		var list api.UserList
		if err := c.do(ctx, http.MethodGet, "/v1/users", nil, &list); err != nil {
			return err
		}
		for _, u := range list.Users {
			state := ""
			if u.Disabled {
				state = "  disabled"
			}
			if !u.HasPassword {
				state += "  no password"
			}
			fmt.Printf("%-20s %-7s%s\n", printable(u.Name), u.Role, state)
		}
		return nil
	case "add":
		flags := flag.NewFlagSet("user add", flag.ContinueOnError)
		admin := flags.Bool("admin", false, "make the account an admin")
		fromStdin := flags.Bool("password-stdin", false, "read the password from standard input")
		if err := flags.Parse(rest); err != nil || flags.NArg() != 1 {
			return errors.New("usage: aether user add [-admin] [-password-stdin] NAME")
		}
		password, err := newPassword(*fromStdin)
		if err != nil {
			return err
		}
		role := "member"
		if *admin {
			role = "admin"
		}
		var u struct{ Name, Role string }
		if err := c.do(ctx, http.MethodPost, "/v1/users", api.NewUser{Name: flags.Arg(0), Password: password, Role: api.Role(role)}, &u); err != nil {
			return err
		}
		fmt.Printf("added %s, %s\n", printable(u.Name), u.Role)
		return nil
	case "passwd":
		flags := flag.NewFlagSet("user passwd", flag.ContinueOnError)
		fromStdin := flags.Bool("password-stdin", false, "read the password from standard input")
		if err := flags.Parse(rest); err != nil || flags.NArg() != 1 {
			return errors.New("usage: aether user passwd [-password-stdin] NAME")
		}
		password, err := newPassword(*fromStdin)
		if err != nil {
			return err
		}
		return c.do(ctx, http.MethodPatch, "/v1/users/"+url.PathEscape(flags.Arg(0)), api.UserChange{Password: &password}, nil)
	case "disable", "enable":
		if len(rest) != 1 {
			return fmt.Errorf("usage: aether user %s NAME", verb)
		}
		off := verb == "disable"
		return c.do(ctx, http.MethodPatch, "/v1/users/"+url.PathEscape(rest[0]), api.UserChange{Disabled: &off}, nil)
	case "role":
		if len(rest) != 2 {
			return errors.New("usage: aether user role NAME admin|member")
		}
		role := api.Role(rest[1])
		return c.do(ctx, http.MethodPatch, "/v1/users/"+url.PathEscape(rest[0]), api.UserChange{Role: &role}, nil)
	case "remove":
		if len(rest) != 1 {
			return errors.New("usage: aether user remove NAME")
		}
		return c.do(ctx, http.MethodDelete, "/v1/users/"+url.PathEscape(rest[0]), nil, nil)
	}
	return errors.New(usage)
}

// newPassword reads a new password: twice from the terminal without showing
// it, or once from standard input.
func newPassword(fromStdin bool) (string, error) {
	if fromStdin {
		line, err := bufio.NewReader(io.LimitReader(os.Stdin, 4096)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	first, err := readHidden("Password: ")
	if err != nil {
		return "", err
	}
	again, err := readHidden("Again: ")
	if err != nil {
		return "", err
	}
	if first != again {
		return "", errors.New("the two passwords differ")
	}
	return first, nil
}

// readHidden reads a line from the terminal with echo off.
func readHidden(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return "", errors.New("not a terminal; use -password-stdin")
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO
	quiet.Lflag |= unix.ICANON | unix.ISIG
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, &quiet); err != nil {
		return "", err
	}
	defer unix.IoctlSetTermios(fd, unix.TIOCSETA, old)
	fmt.Fprint(os.Stderr, prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	fmt.Fprintln(os.Stderr)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
