package api

import (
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

var (
	serverName = regexp.MustCompile(`^[a-zA-Z0-9-]{1,32}$`)
	envName    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
)

// reservedEnv would change how the server or its launcher runs.
var reservedEnv = regexp.MustCompile(`^(PATH|HOME|TMPDIR|LANG|DYLD_.*|LD_.*|NODE_OPTIONS|PYTHON.*)$`)

func (s *Server) putServer(w http.ResponseWriter, r *http.Request) {
	var req mcp.Server
	if !s.decode(w, r, &req) {
		return
	}
	expandProgram(req.Argv)
	valid := serverName.MatchString(req.Name) && len(req.Argv) > 0 && len(req.Argv) <= 40 && filepath.IsAbs(req.Argv[0])
	for variable, item := range req.Secrets {
		valid = valid && envName.MatchString(variable) && !reservedEnv.MatchString(variable) && item != ""
	}
	if !valid {
		s.fail(w, http.StatusBadRequest, "invalid_request",
			"a server needs a name of letters, digits or '-', an absolute program path, and valid secret names")
		return
	}
	if err := s.Tools.CheckServer(req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := s.Store.PutMCPServer(r.Context(), req); err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, req)
}

func (s *Server) listServers(w http.ResponseWriter, r *http.Request) {
	servers, err := s.Store.MCPServers(r.Context())
	if err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, MCPServerList{Servers: append([]mcp.Server{}, servers...)})
}

func (s *Server) deleteServer(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteMCPServer(r.Context(), r.PathValue("name")); err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) serverTools(w http.ResponseWriter, r *http.Request) {
	server, err := s.Store.MCPServer(r.Context(), r.PathValue("name"))
	if err != nil {
		s.error(w, err)
		return
	}
	// Starting a server can take longer than the usual write deadline.
	_ = http.NewResponseController(w).SetWriteDeadline(slowDeadline())
	offered, err := s.Tools.ServerTools(r.Context(), server)
	if err != nil {
		s.fail(w, http.StatusBadGateway, "server_failed", err.Error())
		return
	}
	out := MCPToolList{Tools: make([]MCPTool, 0, len(offered))}
	for _, t := range offered {
		out.Tools = append(out.Tools, MCPTool{
			Name: t.Name, Description: t.Description, ReadOnly: slices.Contains(server.ReadOnly, t.Name),
		})
	}
	s.respond(w, http.StatusOK, out)
}

func slowDeadline() time.Time { return time.Now().Add(2 * time.Minute) }
