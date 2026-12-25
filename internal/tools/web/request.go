package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

const (
	maxRequestBody = 32 << 10
	// maxErrorText is how much of a failed response is shown.
	maxErrorText = 500
)

var requestMethods = []string{"POST", "PUT", "PATCH", "DELETE"}

// request is a validated http_request call.
type request struct {
	method, url, kind, body string
}

// contentTypes maps the two kinds of body to what is sent.
var contentTypes = map[string]string{"json": "application/json", "text": "text/plain; charset=utf-8"}

// parseRequest checks a call. Everything that is sent is in the approval.
func parseRequest(a agent.Agent, args toolkit.Args) (request, error) {
	var r request
	r.method, _ = args["method"].(string)
	r.body, _ = args["body"].(string)
	r.kind, _ = args["content_type"].(string)
	if r.kind == "" {
		r.kind = "json"
	}
	u, err := parseURL(a, args)
	switch {
	case !slices.Contains(requestMethods, r.method):
		return r, fmt.Errorf("method must be one of %s; use web_fetch to read", strings.Join(requestMethods, ", "))
	case err != nil:
		return r, err
	case contentTypes[r.kind] == "":
		return r, errors.New("content_type must be json or text")
	case len(r.body) > maxRequestBody || !utf8.ValidString(r.body) || strings.ContainsFunc(r.body, toolkit.Hidden):
		return r, fmt.Errorf("body must be plain text of at most %d bytes, without control or text-direction characters", maxRequestBody)
	case r.kind == "json" && r.body != "" && !json.Valid([]byte(r.body)):
		return r, errors.New("the body is not valid JSON")
	}
	r.url = u.String()
	return r, nil
}

// requestTool sends data to a listed site. It changes something outside, so
// every call is approved, and one whose outcome is unclear is never repeated.
func (c *Client) requestTool() toolkit.Tool {
	return toolkit.Tool{
		Name: "http_request", Version: "1", Outside: true, Needs: toolkit.NeedsHosts,
		Context:     func(a agent.Agent) string { return " Allowed sites: " + strings.Join(a.Options.Hosts, ", ") + "." },
		Description: "Send data to a web site with POST, PUT, PATCH, or DELETE. To read a page, use web_fetch.",
		Params: []toolkit.Param{
			{Name: "method", Kind: "string", Required: true, Description: "POST, PUT, PATCH, or DELETE."},
			{Name: "url", Kind: "string", Required: true, Description: "https only."},
			{Name: "body", Kind: "string", Description: "What to send, up to 32 KiB."},
			{Name: "content_type", Kind: "string", Description: "json (default) or text."},
		},
		Timeout: 25 * time.Second, MaxOutput: toolkit.MaxOutput, Run: c.send,
		Preview: func(a agent.Agent, args toolkit.Args) (string, string, error) {
			r, err := parseRequest(a, args)
			if err != nil {
				return "", "", err
			}
			summary := fmt.Sprintf("Send a web request:\n%s %s\nContent type: %s", r.method, r.url, contentTypes[r.kind])
			if r.body != "" {
				summary += "\nBody:\n" + r.body
			}
			return summary, toolkit.Hash([]byte(strings.Join([]string{r.method, r.url, r.kind, r.body}, "\x00"))), nil
		},
	}
}

func (c *Client) send(ctx context.Context, a agent.Agent, args toolkit.Args, call execution.Call) (string, error) {
	r, err := parseRequest(a, args)
	if err != nil {
		return "", err
	}
	if call.Precondition != toolkit.Hash([]byte(strings.Join([]string{r.method, r.url, r.kind, r.body}, "\x00"))) {
		return "", errors.New("the approval does not match this request")
	}
	var body io.Reader
	if r.body != "" {
		body = strings.NewReader(r.body)
	}
	// Knowing whether the request was written tells whether the site may have
	// acted on it.
	var written atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) { written.Store(info.Err == nil) },
	})
	req, err := http.NewRequestWithContext(ctx, r.method, r.url, body)
	if err != nil {
		return "", errors.New("not a usable address")
	}
	req.Header.Set("User-Agent", "aether")
	if r.body != "" {
		req.Header.Set("Content-Type", contentTypes[r.kind])
	}
	// A redirected POST would be sent somewhere the person did not approve.
	client := *c.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		if written.Load() {
			return "", fmt.Errorf("%w: the request was sent, but no answer came back", execution.ErrOutcomeUnknown)
		}
		return "", errors.New("the request could not be sent")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxPageBytes))
	if err != nil {
		return "", fmt.Errorf("%w: the request was sent, but the answer could not be read", execution.ErrOutcomeUnknown)
	}
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	text := ""
	if strings.HasPrefix(kind, "text/") || strings.HasSuffix(kind, "json") || strings.HasSuffix(kind, "xml") {
		text = strings.ToValidUTF8(string(data), "")
		if kind == "text/html" {
			text = pageText(text)
		}
	}
	switch {
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return "", fmt.Errorf("%w: the site answered %d, a redirect, which is not followed", execution.ErrOutcomeUnknown, res.StatusCode)
	case res.StatusCode >= 500:
		// The site broke, or one behind it did not answer in time.
		return "", fmt.Errorf("%w: the site failed with status %d after the request was sent: %s", execution.ErrOutcomeUnknown, res.StatusCode, toolkit.Truncate(text, maxErrorText))
	case res.StatusCode >= 400:
		// The site said no, so it did not act.
		return "", fmt.Errorf("the site returned status %d: %s", res.StatusCode, toolkit.Truncate(text, maxErrorText))
	}
	if text == "" && len(data) > 0 {
		text = fmt.Sprintf("[%d bytes of %s]", len(data), kind)
	}
	return fmt.Sprintf("status %d\n%s", res.StatusCode, toolkit.Truncate(text, pageChunk)), nil
}
