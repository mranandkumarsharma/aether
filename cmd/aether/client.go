package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"unicode"

	"aether/internal/api"
	"aether/internal/config"
	"aether/internal/security"
)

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
	// Nothing to read: no place to put it, or an answer with no body.
	if out == nil || res.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(data).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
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
