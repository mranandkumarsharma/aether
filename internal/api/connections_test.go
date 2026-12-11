package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"aether/internal/tools"
)

// A server receives these environment variables, so ones that would change how
// it or its launcher runs must be refused.
func TestServersThatAreRefused(t *testing.T) {
	h := newHandler(t)
	cases := map[string]string{
		"name with a space":  `{"name":"a b","argv":["/bin/sh"]}`,
		"no name":            `{"argv":["/bin/sh"]}`,
		"no program":         `{"name":"a","argv":[]}`,
		"unknown program":    `{"name":"a","argv":["no-such-program-here"]}`,
		"replaces PATH":      `{"name":"a","argv":["/bin/sh"],"secrets":{"PATH":"item"}}`,
		"loads a library":    `{"name":"a","argv":["/bin/sh"],"secrets":{"DYLD_INSERT_LIBRARIES":"item"}}`,
		"options for node":   `{"name":"a","argv":["/bin/sh"],"secrets":{"NODE_OPTIONS":"item"}}`,
		"path for python":    `{"name":"a","argv":["/bin/sh"],"secrets":{"PYTHONPATH":"item"}}`,
		"lower case name":    `{"name":"a","argv":["/bin/sh"],"secrets":{"token":"item"}}`,
		"no keychain item":   `{"name":"a","argv":["/bin/sh"],"secrets":{"TOKEN":""}}`,
		"a field it ignores": `{"name":"a","argv":["/bin/sh"],"env":{"A":"b"}}`,
	}
	for name, body := range cases {
		if rec := call(h, "PUT", "/v1/mcp/servers", "secret", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	var list MCPServerList
	if err := json.Unmarshal(call(h, "GET", "/v1/mcp/servers", "secret", "").Body.Bytes(), &list); err != nil || len(list.Servers) != 0 {
		t.Fatalf("stored = %+v, %v", list.Servers, err)
	}
}

func TestAddingAndRemovingServers(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	body := `{"name":"box","argv":["/bin/echo","hello"],"secrets":{"BOX_TOKEN":"item"},"read_only":["look"]}`
	if rec := call(h, "PUT", "/v1/mcp/servers", "secret", body); rec.Code != http.StatusOK {
		t.Fatalf("add = %d %s", rec.Code, rec.Body)
	}
	var list MCPServerList
	if err := json.Unmarshal(call(h, "GET", "/v1/mcp/servers", "secret", "").Body.Bytes(), &list); err != nil ||
		len(list.Servers) != 1 || list.Servers[0].Name != "box" || list.Servers[0].ReadOnly[0] != "look" {
		t.Fatalf("list = %+v, %v", list.Servers, err)
	}
	// A browser that may not grant access cannot see or change servers.
	session := signedIn(t, h)
	for _, c := range [][2]string{{"GET", "/v1/mcp/servers"}, {"PUT", "/v1/mcp/servers"}, {"DELETE", "/v1/mcp/servers/box"}} {
		if rec := browse(h, c[0], c[1], session, body, nil); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s from a browser = %d", c[0], c[1], rec.Code)
		}
	}
	// Without a way to read its secret, the server is not started.
	if rec := call(h, "GET", "/v1/mcp/servers/box/tools", "secret", ""); rec.Code != http.StatusBadGateway {
		t.Errorf("tools without secrets = %d %s", rec.Code, rec.Body)
	}
	s.Tools.(*tools.Runtime).Secret = func(context.Context, string) (string, error) { return "value", nil }
	for path, want := range map[string]int{
		// echo is not an MCP server.
		"/v1/mcp/servers/box/tools":  http.StatusBadGateway,
		"/v1/mcp/servers/none/tools": http.StatusNotFound,
	} {
		if rec := call(h, "GET", path, "secret", ""); rec.Code != want {
			t.Errorf("%s = %d %s, want %d", path, rec.Code, rec.Body, want)
		}
	}
	if rec := call(h, "DELETE", "/v1/mcp/servers/box", "secret", ""); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body)
	}
	if rec := call(h, "DELETE", "/v1/mcp/servers/box", "secret", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("remove twice = %d", rec.Code)
	}
}
