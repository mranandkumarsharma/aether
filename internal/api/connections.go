package api

import (
	"context"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"aether/internal/mcp"
)

type MCPServerList struct {
	Servers []mcp.Server `json:"servers"`
}

type MCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"read_only"`
}

type MCPToolList struct {
	Tools []MCPTool `json:"tools"`
}

// connectionStore holds the MCP servers the user added.
type connectionStore interface {
	PutMCPServer(ctx context.Context, server mcp.Server) error
	MCPServer(ctx context.Context, name string) (mcp.Server, error)
	MCPServers(ctx context.Context) ([]mcp.Server, error)
	DeleteMCPServer(ctx context.Context, name string) error
}

// ServerChecker vets and starts MCP servers.
type ServerChecker interface {
	CheckServer(server mcp.Server) error
	ServerTools(ctx context.Context, server mcp.Server) ([]mcp.Tool, error)
}

// connectionAPI serves the user's MCP servers.
type connectionAPI struct {
	replier
	store connectionStore
	tools ServerChecker
}

func (h *connectionAPI) routes() []route {
	return []route{
		{"PUT /v1/mcp/servers", h.put, false},
		{"GET /v1/mcp/servers", h.list, false},
		{"DELETE /v1/mcp/servers/{name}", h.delete, false},
		{"GET /v1/mcp/servers/{name}/tools", h.listTools, false},
	}
}

var (
	serverName = regexp.MustCompile(`^[a-zA-Z0-9-]{1,32}$`)
	envName    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
)

// reservedEnv would change how the server or its launcher runs.
var reservedEnv = regexp.MustCompile(`^(PATH|HOME|TMPDIR|LANG|DYLD_.*|LD_.*|NODE_OPTIONS|PYTHON.*)$`)

func (h *connectionAPI) put(w http.ResponseWriter, r *http.Request) {
	var req mcp.Server
	if !h.decode(w, r, &req) {
		return
	}
	expandProgram(req.Argv)
	valid := serverName.MatchString(req.Name) && len(req.Argv) > 0 && len(req.Argv) <= 40 && filepath.IsAbs(req.Argv[0])
	for variable, item := range req.Secrets {
		valid = valid && envName.MatchString(variable) && !reservedEnv.MatchString(variable) && item != ""
	}
	if !valid {
		h.fail(w, http.StatusBadRequest, "invalid_request",
			"a server needs a name of letters, digits or '-', an absolute program path, and valid secret names")
		return
	}
	if err := h.tools.CheckServer(req); err != nil {
		h.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := h.store.PutMCPServer(r.Context(), req); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, req)
}

func (h *connectionAPI) list(w http.ResponseWriter, r *http.Request) {
	servers, err := h.store.MCPServers(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, MCPServerList{Servers: append([]mcp.Server{}, servers...)})
}

func (h *connectionAPI) delete(w http.ResponseWriter, r *http.Request) {
	if err := h.store.DeleteMCPServer(r.Context(), r.PathValue("name")); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *connectionAPI) listTools(w http.ResponseWriter, r *http.Request) {
	server, err := h.store.MCPServer(r.Context(), r.PathValue("name"))
	if err != nil {
		h.error(w, err)
		return
	}
	// Starting a server can take longer than the usual write deadline.
	_ = http.NewResponseController(w).SetWriteDeadline(slowDeadline())
	offered, err := h.tools.ServerTools(r.Context(), server)
	if err != nil {
		h.fail(w, http.StatusBadGateway, "server_failed", err.Error())
		return
	}
	out := MCPToolList{Tools: make([]MCPTool, 0, len(offered))}
	for _, t := range offered {
		out.Tools = append(out.Tools, MCPTool{
			Name: t.Name, Description: t.Description, ReadOnly: slices.Contains(server.ReadOnly, t.Name),
		})
	}
	h.respond(w, http.StatusOK, out)
}

func slowDeadline() time.Time { return time.Now().Add(2 * time.Minute) }
