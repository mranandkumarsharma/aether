package mcptool

import (
	"path/filepath"
	"testing"

	"aether/internal/mcp"
	"aether/internal/sandbox"
)

func TestAServerMayChangeOnlyTheFoldersItIsGiven(t *testing.T) {
	folder, _ := filepath.EvalSymlinks(t.TempDir())
	protected, _ := filepath.EvalSymlinks(t.TempDir())
	s := mcp.Server{Argv: []string{"/usr/local/bin/npx", "-y", "server-filesystem", folder, "relative/dir", "/no/such/folder", "--flag"}}
	p, err := serverPolicy(protected, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Writable) != 1 || p.Writable[0] != folder || p.Protected != protected || p.Network != sandbox.Any {
		t.Errorf("policy = %+v", p)
	}
}
