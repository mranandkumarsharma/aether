// Package docs reads the text of documents for file search: Word, RTF and
// OpenDocument files with the Mac's textutil, and PDFs with PDFKit, through
// osascript. Nothing needs installing.
//
// A document may be made to attack the program that reads it, so each is read
// inside the sandbox: no network, nothing written but temporary files,
// nothing of the home folder read but the document's own folder, and none of
// Aether's data.
package docs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"aether/internal/sandbox"
)

// Kinds are the extensions read as documents.
var Kinds = map[string]bool{".pdf": true, ".docx": true, ".doc": true, ".rtf": true, ".odt": true}

const (
	// MaxText is the most text kept from one document.
	MaxText = 1 << 20
	timeout = 60 * time.Second
)

// pdfScript prints a PDF's text. The path comes as an argument, never as
// part of the script.
const pdfScript = `ObjC.import('PDFKit');
function run(argv) {
  const doc = $.PDFDocument.alloc.initWithURL($.NSURL.fileURLWithPath(argv[0]));
  if (doc.isNil()) { throw new Error('not a PDF that can be read'); }
  if (doc.isLocked) { throw new Error('the PDF is locked with a password'); }
  const text = doc.string;
  return text.isNil() ? '' : ObjC.unwrap(text);
}`

// Reader reads documents, keeping Aether's data folder out of reach.
type Reader struct {
	Protected string
	// run runs a program and gives what it printed; tests replace it.
	run func(ctx context.Context, argv []string) ([]byte, error)
}

// New returns a reader that runs the Mac's programs in the sandbox.
func New(protected string) *Reader { return &Reader{Protected: protected} }

// Text gives a document's text.
func (r *Reader) Text(ctx context.Context, path string) (string, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if !Kinds[ext] {
		return "", fmt.Errorf("%s files are not documents that are read", ext)
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("the path must be a full path")
	}
	var argv []string
	if ext == ".pdf" {
		argv = []string{"/usr/bin/osascript", "-l", "JavaScript", "-e", pdfScript, path}
	} else {
		argv = []string{"/usr/bin/textutil", "-convert", "txt", "-stdout", "-encoding", "UTF-8", "--", path}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	run := r.run
	if run == nil {
		run = r.sandboxed
	}
	out, err := run(ctx, argv)
	if err != nil {
		return "", err
	}
	if len(out) > MaxText {
		out = out[:MaxText]
		for len(out) > 0 && !utf8.Valid(out) {
			out = out[:len(out)-1]
		}
	}
	if !utf8.Valid(out) {
		return "", errors.New("the text read is not UTF-8")
	}
	return string(bytes.ReplaceAll(out, []byte{0}, nil)), nil
}

func (r *Reader) sandboxed(ctx context.Context, argv []string) ([]byte, error) {
	if runtime.GOOS != "darwin" {
		return nil, errors.New("documents are read on macOS only")
	}
	policy, err := sandbox.For(r.Protected, sandbox.None)
	if err != nil {
		return nil, err
	}
	policy.HideHome = true
	policy.Readable = []string{filepath.Dir(argv[len(argv)-1])}
	wrapped, err := policy.Wrap(argv)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, wrapped[0], wrapped[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &limited{&stdout, MaxText + 4}, &limited{&stderr, 4096}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("reading the document took too long")
		}
		why := strings.TrimSpace(stderr.String())
		if i := strings.LastIndex(why, "Error: "); i >= 0 {
			why = why[i+len("Error: "):]
		}
		if why == "" {
			why = err.Error()
		}
		return nil, fmt.Errorf("could not read the document: %s", clip(why, 200))
	}
	return stdout.Bytes(), nil
}

// limited keeps at most n bytes and drops the rest.
type limited struct {
	b *bytes.Buffer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.n - l.b.Len(); room > 0 {
		l.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
