package search

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaxFileSize is the largest text file indexed, and MaxDocumentSize the
// largest document.
const (
	MaxFileSize     = 2 << 20
	MaxDocumentSize = 20 << 20
)

// documentKinds are read through the indexer's Extract, as prose.
var documentKinds = map[string]bool{".pdf": true, ".docx": true, ".doc": true, ".rtf": true, ".odt": true}

// Document says whether a file is a document (PDF, Word, RTF, OpenDocument),
// whose text is extracted rather than read as it is.
func Document(path string) bool { return documentKinds[strings.ToLower(filepath.Ext(path))] }

// textKinds are the extensions read as text, and how each is split.
var textKinds = map[string]kind{
	".md": markdown, ".markdown": markdown, ".txt": prose, ".org": org, ".rst": prose, ".text": prose,
	".csv": table, ".tsv": table,
	".json": code, ".yaml": code, ".yml": code, ".toml": code, ".html": prose, ".htm": prose, ".xml": code,
	".go": code, ".py": code, ".js": code, ".ts": code, ".tsx": code, ".jsx": code, ".java": code, ".rs": code,
	".c": code, ".h": code, ".cpp": code, ".hpp": code, ".rb": code, ".sh": code, ".sql": code, ".swift": code,
	".kt": code, ".css": code, ".lua": code, ".php": code,
}

// skippedFolders are never walked into.
var skippedFolders = []string{"node_modules", "vendor", "dist", "build", "__pycache__", "target", ".git"}

// secret says whether a file's name looks like it holds a secret. Such a file
// is never indexed, whatever the settings.
func secret(name string) bool {
	n := strings.ToLower(name)
	switch {
	case strings.HasPrefix(n, ".env"), strings.HasPrefix(n, "id_rsa"), strings.HasPrefix(n, "id_ed25519"), strings.HasPrefix(n, "id_ecdsa"),
		n == ".netrc", n == ".npmrc", n == ".pypirc", strings.Contains(n, "credentials"), strings.Contains(n, "secret"):
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".kdbx", ".keychain", ".keychain-db", ".gpg", ".asc"} {
		if strings.HasSuffix(n, ext) {
			return true
		}
	}
	return false
}

// SkipFolder says whether a folder (its base name) is not walked into.
func SkipFolder(name string) bool {
	return strings.HasPrefix(name, ".") || slices.Contains(skippedFolders, name)
}

// Indexable says whether a file is indexed, by its name and size, and if not,
// why not. Its content is checked as it is read.
func Indexable(path string, size int64) (bool, string) {
	name := filepath.Base(path)
	switch {
	case secret(name):
		return false, "it may hold a secret"
	case strings.HasPrefix(name, "."):
		return false, "it is hidden"
	case Document(name) && size > MaxDocumentSize:
		return false, "it is a document over 20 MB"
	case Document(name):
		return true, ""
	case size > MaxFileSize:
		return false, "it is over 2 MB"
	}
	if _, ok := textKinds[strings.ToLower(filepath.Ext(name))]; !ok {
		return false, "it is not a kind of text file that is indexed"
	}
	return true, ""
}

// readable says whether content is text: UTF-8 with no NUL byte early on.
func readable(content []byte) bool {
	head := content[:min(len(content), 8192)]
	return !bytes.Contains(head, []byte{0}) && utf8.Valid(content)
}
