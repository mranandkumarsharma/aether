// Package web implements web_fetch and http_request, limited to listed public
// sites.
package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

const (
	maxPageBytes = 1 << 20
	pageChunk    = 6 << 10
)

// cgnat is shared address space that is not reachable from the public internet.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// reserved are ranges no site has, besides those netip knows: "this" network,
// IETF protocol assignments, and the old class E; and IPv6 ranges that wrap an
// IPv4 address in a way of their own (IPv4-compatible, local NAT64, Teredo).
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2001::/32"),
}

// These carry an IPv4 address: a NAT64 one, as a network of IPv6 only gives
// for a site with IPv4 only, in its last 4 bytes, and a 6to4 one after its
// prefix. Where they lead is where that address is.
var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// public reports whether an address is on the public internet.
func public(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	switch all := addr.As16(); {
	case nat64.Contains(addr):
		return public(all[12:16])
	case sixToFour.Contains(addr):
		return public(all[2:6])
	}
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() &&
		!addr.IsLinkLocalUnicast() && !cgnat.Contains(addr) &&
		!slices.ContainsFunc(reserved, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// webClient connects only to public addresses. The address is checked at the
// moment of connecting, so a name that changes its answer cannot get through.
func webClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	return &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
				if err != nil {
					return nil, err
				}
				for _, ip := range ips {
					if !public(ip) {
						return nil, errors.New("address is not on the public internet")
					}
				}
				if len(ips) == 0 {
					return nil, errors.New("host has no address")
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
			},
		},
	}
}

// allowedURL accepts only https URLs on a listed host and the standard port.
func allowedURL(a agent.Agent, u *url.URL) error {
	switch {
	case u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443"):
		return errors.New("only plain https addresses are allowed")
	case !slices.Contains(a.Options.Hosts, strings.ToLower(u.Hostname())):
		return fmt.Errorf("allowed sites are: %s", strings.Join(a.Options.Hosts, ", "))
	}
	return nil
}

func parseURL(a agent.Agent, args toolkit.Args) (*url.URL, error) {
	raw, _ := args["url"].(string)
	// Only visible ASCII, so nothing can be tucked into an address unseen.
	if len(raw) > 2048 || strings.ContainsFunc(raw, func(c rune) bool { return c <= ' ' || c > '~' }) {
		return nil, errors.New("not a usable address")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("not a usable address")
	}
	return u, allowedURL(a, u)
}

// Every fetch is approved: the address itself can carry data out, including
// text the agent was given as input.
func always(agent.Agent) bool { return true }

// Client holds the HTTP client; tests replace it to reach a local server.
type Client struct{ HTTP *http.Client }

// NewClient connects only to public addresses.
func NewClient() *Client { return &Client{HTTP: webClient()} }

// Look reads a page as web_fetch does, with the same rules (https, an allowed
// host, public addresses, text only), for a workflow's watch, which a person
// approved once for its whole length.
func (c *Client) Look(ctx context.Context, a agent.Agent, address string) (string, error) {
	return c.fetch(ctx, a, toolkit.Args{"url": address}, execution.Call{})
}

const maxHosts = 20

var hostName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// Prepare validates and normalizes the sites an agent may read.
func Prepare(a *agent.Agent) error {
	hosts := a.Options.Hosts
	if len(hosts) > maxHosts {
		return fmt.Errorf("at most %d hosts", maxHosts)
	}
	for i, h := range hosts {
		h = strings.ToLower(h)
		if !hostName.MatchString(h) || net.ParseIP(h) != nil {
			return fmt.Errorf("%q is not a host name such as docs.example.com", hosts[i])
		}
		hosts[i] = h
	}
	return nil
}

// Tools returns web_fetch, which reads, and http_request, which sends.
func Tools(client *Client) []toolkit.Tool {
	return []toolkit.Tool{client.tool(), client.requestTool()}
}

func (c *Client) tool() toolkit.Tool {
	return toolkit.Tool{
		Name: "web_fetch", Version: "1", ReadOnly: true, Outside: true, Needs: toolkit.NeedsHosts, Ask: always,
		Context:     func(a agent.Agent) string { return " Allowed sites: " + strings.Join(a.Options.Hosts, ", ") + "." },
		Description: "Read a web page as text.",
		Params: []toolkit.Param{
			{Name: "url", Kind: "string", Required: true, Description: "https only."},
			{Name: "offset", Kind: "integer", Description: "Starting byte; default 0."},
		},
		Timeout: 25 * time.Second, MaxOutput: toolkit.MaxOutput, Run: c.fetch,
		Preview: func(a agent.Agent, args toolkit.Args) (string, string, error) {
			u, err := parseURL(a, args)
			if err != nil {
				return "", "", err
			}
			return "Fetch web page:\n" + u.String(), "web", nil
		},
	}
}

var (
	dropped = regexp.MustCompile(`(?is)<(script|style|noscript|svg|head)\b.*?</(script|style|noscript|svg|head)>|<!--.*?-->`)
	blocks  = regexp.MustCompile(`(?i)</?(p|div|br|li|h[1-6]|tr|section|article)\b[^>]*>`)
	tags    = regexp.MustCompile(`(?s)<[^>]*>`)
	spaces  = regexp.MustCompile(`[ \t\r]+`)
	newline = regexp.MustCompile(`\n\s*\n+`)
)

func pageText(body string) string {
	body = dropped.ReplaceAllString(body, " ")
	body = blocks.ReplaceAllString(body, "\n")
	body = html.UnescapeString(tags.ReplaceAllString(body, " "))
	body = spaces.ReplaceAllString(body, " ")
	return strings.TrimSpace(newline.ReplaceAllString(body, "\n"))
}

func (c *Client) fetch(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	u, err := parseURL(a, args)
	if err != nil {
		return "", err
	}
	client := *c.HTTP
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 {
			return errors.New("too many redirects")
		}
		return allowedURL(a, req.URL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", errors.New("not a usable address")
	}
	req.Header.Set("User-Agent", "aether")
	res, err := client.Do(req)
	if err != nil {
		return "", errors.New("the page could not be fetched")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the site returned status %d", res.StatusCode)
	}
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if !strings.HasPrefix(kind, "text/") && !strings.HasSuffix(kind, "json") && !strings.HasSuffix(kind, "xml") {
		return "", errors.New("that address is not a text page")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxPageBytes))
	if err != nil {
		return "", errors.New("the page could not be read")
	}
	text := strings.ToValidUTF8(string(data), "")
	if kind == "text/html" {
		text = pageText(text)
	}
	offset, _ := args["offset"].(int64)
	if offset < 0 || offset > int64(len(text)) {
		return "", fmt.Errorf("offset must be between 0 and %d", len(text))
	}
	for offset < int64(len(text)) && !utf8.RuneStart(text[offset]) {
		offset++
	}
	rest := text[offset:]
	chunk := toolkit.Truncate(rest, pageChunk)
	if len(chunk) < len(rest) {
		chunk += fmt.Sprintf("\n[%d bytes remain; use offset %d to continue]",
			len(rest)-len(chunk), offset+int64(len(chunk)))
	}
	return chunk, nil
}
