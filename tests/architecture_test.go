package tests

import (
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// modules lists every Go package and what it may import, apart from the
// standard library. Test files are not checked. A new import here is a design
// decision: see docs/modules.md before adding one.
var modules = map[string]string{
	// Programs. Only the daemon chooses concrete implementations.
	"cmd/aetherd": "accounts agent api attention audit config docs execution imap inference inference/fake inference/gemini inference/groq " +
		"replay rules scheduler search security storage/sqlite telegram tools tools/mail tools/notify ui workflow",
	"cmd/aether": "agent api config imap mcp replay search security golang.org/x/sys/unix",

	// Types with no dependencies of their own.
	"internal/id":       "",
	"internal/config":   "",
	"internal/text":     "",
	"internal/memory":   "",
	"internal/mcp":      "sandbox",
	"internal/sandbox":  "",
	"internal/agent":    "id",
	"internal/security": "",
	"internal/accounts": "agent modernc.org/sqlite",
	"internal/audit":    "modernc.org/sqlite",

	// The engine and what sits directly around it.
	"internal/inference": "",
	"internal/execution": "agent id inference",
	"internal/scheduler": "execution",
	// Tells a person that something is waiting. It reads what the store holds.
	"internal/attention": "execution workflow",
	"internal/workflow":  "agent execution id text",
	// Brings what waits to the owner's phone, through a store and functions
	// it is given.
	"internal/telegram": "text",
	// Rules that let routine calls run without asking.
	"internal/rules": "",
	// Reads mail from the owner's mail server, and only reads.
	"internal/imap":          "text golang.org/x/text/encoding/htmlindex",
	"internal/imap/imaptest": "",
	// Reads documents' text for search, in the sandbox.
	"internal/docs": "sandbox",
	// Indexes chosen folders and searches them, through a store it is given.
	"internal/search": "",
	// Replays a recorded run, in a database it is given, with recorded results.
	"internal/replay": "agent execution inference",

	// Model providers. They never see tools or storage.
	"internal/inference/httpapi":       "",
	"internal/inference/groq":          "inference inference/httpapi",
	"internal/inference/gemini":        "inference inference/httpapi",
	"internal/inference/fake":          "inference",
	"internal/inference/inferencetest": "inference inference/httpapi",

	// Storage implements the interfaces; nothing but the daemon imports it.
	"internal/storage/sqlite": "agent execution id mcp memory rules search telegram workflow migrations modernc.org/sqlite",
	"migrations":              "",

	// The tool runtime, then one package per kind of tool. Kinds do not import
	// one another.
	"internal/tools": "agent execution imap inference mcp search text tools/clock tools/code tools/command tools/mac tools/mail tools/edit tools/files " +
		"tools/fsguard tools/git tools/indexsearch tools/mcptool tools/notify tools/organize tools/python tools/recall tools/skills tools/toolkit tools/web",
	"internal/tools/toolkit":     "agent execution",
	"internal/tools/fsguard":     "",
	"internal/tools/clock":       "agent execution tools/toolkit",
	"internal/tools/code":        "agent execution sandbox tools/toolkit",
	"internal/tools/mac":         "agent execution tools/toolkit",
	"internal/tools/mail":        "agent execution imap tools/toolkit",
	"internal/tools/command":     "agent execution sandbox tools/fsguard tools/toolkit",
	"internal/tools/edit":        "agent execution tools/fsguard tools/toolkit",
	"internal/tools/files":       "agent execution tools/fsguard tools/toolkit",
	"internal/tools/git":         "agent execution tools/fsguard tools/toolkit",
	"internal/tools/mcptool":     "agent execution mcp sandbox tools/fsguard tools/toolkit github.com/santhosh-tekuri/jsonschema/v6",
	"internal/tools/notify":      "agent execution tools/toolkit",
	"internal/tools/indexsearch": "agent execution search tools/toolkit",
	"internal/tools/organize":    "agent execution tools/fsguard tools/toolkit golang.org/x/sys/unix",
	"internal/tools/python":      "agent execution sandbox tools/fsguard tools/toolkit worker",
	"internal/tools/recall":      "agent execution tools/toolkit",
	"internal/tools/skills":      "agent execution tools/fsguard tools/toolkit",
	"internal/tools/web":         "agent execution tools/toolkit",
	"internal/worker":            "sandbox",

	// Rules that apply however a request arrives.
	"internal/registry": "agent inference",

	// Delivery. It reaches tools and storage only through its own interfaces.
	"internal/api": "accounts agent audit execution inference mcp memory registry replay rules search security ui workflow",
	"internal/ui":  "",
}

// short drops the module prefix, matching how modules names packages.
func short(importPath string) string {
	name, ok := strings.CutPrefix(importPath, "aether/")
	if !ok {
		return importPath
	}
	return strings.TrimPrefix(name, "internal/")
}

func TestModuleBoundaries(t *testing.T) {
	root := ".."
	imports := map[string]map[string]bool{} // package folder -> what it imports
	documented := map[string]bool{}
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if file != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "bin") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Dir(file))
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(rel)
		if imports[pkg] == nil {
			imports[pkg] = map[string]bool{}
		}
		documented[pkg] = documented[pkg] || f.Doc != nil
		for _, spec := range f.Imports {
			name, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			// Standard library paths have no dot in their first element.
			first, _, _ := strings.Cut(name, "/")
			if first == "aether" || strings.Contains(first, ".") {
				imports[pkg][short(name)] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, pkg := range slices.Sorted(maps.Keys(imports)) {
		list, listed := modules[pkg]
		if !listed {
			t.Errorf("%s is not listed in modules; add it with what it may import", pkg)
			continue
		}
		if !documented[pkg] {
			t.Errorf("%s needs a package comment saying what it is for", path.Join(pkg, "*.go"))
		}
		allowed := strings.Fields(list)
		for _, name := range slices.Sorted(maps.Keys(imports[pkg])) {
			if !slices.Contains(allowed, name) {
				t.Errorf("%s must not import %s", pkg, name)
			}
		}
		for _, name := range allowed {
			if !imports[pkg][name] {
				t.Errorf("%s no longer imports %s; remove it from modules", pkg, name)
			}
		}
	}
	for pkg := range modules {
		if imports[pkg] == nil {
			t.Errorf("%s is listed in modules but does not exist", pkg)
		}
	}
}
