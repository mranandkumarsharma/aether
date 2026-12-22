package docs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aether/internal/sandbox"
	"aether/internal/search"
)

// onePagePDF is a PDF with one line of text, made by hand.
func onePagePDF(text string) []byte {
	content := "BT /F1 12 Tf 72 720 Td (" + text + ") Tj ET"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	out := "%PDF-1.4\n"
	var offsets []int
	for i, o := range objs {
		offsets = append(offsets, len(out))
		out += fmt.Sprintf("%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := len(out)
	out += fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offsets {
		out += fmt.Sprintf("%010d 00000 n \n", o)
	}
	return []byte(out + fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref))
}

// TestDocumentsAreReadInTheSandbox reads a real Word file, RTF and PDF with
// the Mac's own programs, inside the sandbox.
func TestDocumentsAreReadInTheSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" || !sandbox.Available() {
		t.Skip("reads documents with macOS programs")
	}
	dir := t.TempDir()
	plain := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(plain, []byte("The secret word is pear.\nApples, too.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"docx", "rtf", "odt"} {
		if out, err := exec.Command("/usr/bin/textutil", "-convert", kind, plain, "-output", filepath.Join(dir, "a."+kind)).CombinedOutput(); err != nil {
			t.Fatalf("make %s: %v %s", kind, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.pdf"), onePagePDF("The secret word is pear."), 0o600); err != nil {
		t.Fatal(err)
	}
	r := New(t.TempDir())
	for _, kind := range []string{"docx", "rtf", "odt", "pdf"} {
		text, err := r.Text(context.Background(), filepath.Join(dir, "a."+kind))
		if err != nil || !strings.Contains(text, "The secret word is pear.") {
			t.Errorf("%s: %q, %v", kind, text, err)
		}
	}
	// Not a document after all.
	broken := filepath.Join(dir, "broken.pdf")
	if err := os.WriteFile(broken, []byte("not a pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Text(context.Background(), broken); err == nil || !strings.Contains(err.Error(), "could not read the document") {
		t.Errorf("broken: %v", err)
	}
}

func TestWhatIsReadIsBounded(t *testing.T) {
	var argv []string
	r := &Reader{run: func(_ context.Context, a []string) ([]byte, error) {
		argv = a
		return append([]byte(strings.Repeat("é", MaxText/2)), 'x', 0), nil
	}}
	text, err := r.Text(context.Background(), "/docs/-rf.docx")
	if err != nil {
		t.Fatal(err)
	}
	if len(text) > MaxText || strings.ContainsRune(text, 0) || !strings.HasPrefix(text, "éé") {
		t.Errorf("text of %d bytes", len(text))
	}
	// The path comes last, after "--", so a name cannot be an option.
	if argv[len(argv)-1] != "/docs/-rf.docx" || argv[len(argv)-2] != "--" {
		t.Errorf("argv %q", argv)
	}
	for _, bad := range []string{"/docs/a.txt", "relative.pdf"} {
		if _, err := r.Text(context.Background(), bad); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
	r.run = func(context.Context, []string) ([]byte, error) { return []byte{0xff, 0xfe}, nil }
	if _, err := r.Text(context.Background(), "/a.rtf"); err == nil {
		t.Error("took text that is not UTF-8")
	}
	r.run = func(context.Context, []string) ([]byte, error) { return nil, errors.New("boom") }
	if _, err := r.Text(context.Background(), "/a.pdf"); err == nil {
		t.Error("no error")
	}
}

// Search sends here exactly the files this package reads.
func TestSearchAndDocsAgreeOnWhatADocumentIs(t *testing.T) {
	for _, ext := range []string{".pdf", ".docx", ".doc", ".rtf", ".odt", ".txt", ".md", ".pages", ".xlsx"} {
		if search.Document("a"+ext) != Kinds[ext] {
			t.Errorf("%s: search %v, docs %v", ext, search.Document("a"+ext), Kinds[ext])
		}
	}
}
