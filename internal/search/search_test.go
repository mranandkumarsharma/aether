package search

import (
	"fmt"
	"strings"
	"testing"
)

func TestMarkdownSplitsBySection(t *testing.T) {
	doc := "# Pune trip\n\nWe leave on Friday.\n\n## Packing\n\nShoes, a jacket.\n\n## Money\n\nCarry cash."
	ps, err := Split("notes/trip.md", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range ps {
		got = append(got, fmt.Sprintf("%d-%d %s: %s", p.StartLine, p.EndLine, p.Heading, strings.ReplaceAll(p.Text, "\n", "|")))
	}
	want := []string{
		"1-3 Pune trip: # Pune trip|We leave on Friday.",
		"5-7 Pune trip > Packing: ## Packing|Shoes, a jacket.",
		"9-11 Pune trip > Money: ## Money|Carry cash.",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("passages:\n%s", strings.Join(got, "\n"))
	}
	if ps[1].StartByte != strings.Index(doc, "## Packing") {
		t.Errorf("start byte = %d", ps[1].StartByte)
	}
	if ps[0].Hash == ps[1].Hash || len(ps[0].Hash) != 32 {
		t.Errorf("hashes %q %q", ps[0].Hash, ps[1].Hash)
	}
}

func TestLongTextBecomesPassagesNearTheTarget(t *testing.T) {
	var b strings.Builder
	for i := range 200 {
		fmt.Fprintf(&b, "Line %d says something about the kitchen quote and the carpenter.\n", i)
	}
	ps, err := Split("a.txt", []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) < 5 {
		t.Fatalf("%d passages", len(ps))
	}
	for i, p := range ps {
		if len(p.Text) > longest {
			t.Errorf("passage %d is %d bytes", i, len(p.Text))
		}
		// Each passage after the first starts with the line the last ended on.
		if i > 0 && p.StartLine != ps[i-1].EndLine {
			t.Errorf("passage %d starts at %d, the last ended at %d", i, p.StartLine, ps[i-1].EndLine)
		}
	}
	// One line longer than a passage is cut between characters.
	long := strings.Repeat("é", 3000)
	ps, _ = Split("b.txt", []byte(long))
	if len(ps) < 3 || strings.Join(func() []string {
		var s []string
		for _, p := range ps {
			s = append(s, p.Text)
		}
		return s
	}(), "") == "" {
		t.Fatalf("long line: %d passages", len(ps))
	}
}

func TestTablesRepeatTheirHeader(t *testing.T) {
	var b strings.Builder
	b.WriteString("invoice,amount,client\n")
	for i := range 100 {
		fmt.Fprintf(&b, "INV-%d,%d,Acme Corporation of Pune\n", 2200+i, i*100)
	}
	ps, err := Split("invoices.csv", []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) < 2 {
		t.Fatalf("%d passages", len(ps))
	}
	for _, p := range ps {
		if !strings.HasPrefix(p.Text, "invoice,amount,client\n") || p.StartLine < 2 {
			t.Fatalf("a passage without its header: %q", p.Text[:40])
		}
	}
}

func TestWhatIsIndexed(t *testing.T) {
	for path, want := range map[string]bool{
		"notes/a.md": true, "src/main.go": true, "data.csv": true,
		".env": false, ".env.local": false, "server.pem": false, "id_rsa": false, "aws-credentials.txt": false,
		".hidden.md": false, "photo.jpg": false, "report.pdf": true, "plan.docx": true, "secret-plan.docx": false,
	} {
		if got, why := Indexable(path, 100); got != want {
			t.Errorf("%s: %v (%s)", path, got, why)
		}
	}
	if ok, _ := Indexable("big.md", MaxFileSize+1); ok {
		t.Error("a file over 2 MB")
	}
	if _, err := Split("x.md", []byte("a\x00b")); err != ErrNotText {
		t.Errorf("binary: %v", err)
	}
	for _, dir := range []string{".git", "node_modules", ".cache"} {
		if !SkipFolder(dir) {
			t.Errorf("%s is walked into", dir)
		}
	}
}

func TestQueriesNeverPassFTSSyntaxThrough(t *testing.T) {
	for text, want := range map[string]string{
		"kitchen quote":            `"kitchen" AND "quote"*`,
		"INV-2291":                 `"inv 2291"`,
		`"carpenter estimate" oak`: `"carpenter estimate" AND "oak"*`,
		`a OR b NOT c NEAR(d) *:`:  `"a" AND "or" AND "b" AND "not" AND "c" AND "near d"`,
		"parse_config":             `"parse config"`,
	} {
		got, err := Match(text, true)
		if err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", text, got, err, want)
		}
	}
	if _, err := Match(" -- !! ", true); err != ErrNoQuery {
		t.Errorf("no words: %v", err)
	}
	if got, _ := Match("kitchen quote", false); got != `"kitchen" OR "quote"*` {
		t.Errorf("any: %q", got)
	}
}

func TestResultsAreShaped(t *testing.T) {
	hit := func(path string, ord int, text string) Hit {
		return Hit{Path: path, Ord: ord, StartLine: ord*10 + 1, EndLine: ord*10 + 9, Text: text}
	}
	found := []Hit{hit("a", 3, "a3"), hit("a", 4, "a4"), hit("a", 9, "a9"), hit("a", 12, "a12"), hit("b", 1, "b1"), hit("c", 1, "c1")}
	out := shape(found, 5)
	var got []string
	for _, h := range out {
		got = append(got, fmt.Sprintf("%s:%d-%d", h.Path, h.StartLine, h.EndLine))
	}
	// a3 and a4 join; a9 is a's second; a12 is one too many from a.
	if strings.Join(got, " ") != "a:31-49 a:91-99 b:11-19 c:11-19" {
		t.Fatalf("shaped: %v", got)
	}
	if out[0].Score != 1 || out[0].Text != "a3\na4" {
		t.Errorf("first = %+v", out[0])
	}
	big := []Hit{hit("a", 1, strings.Repeat("x", 5000)), hit("b", 1, strings.Repeat("y", 5000))}
	if out := shape(big, 5); len(out) != 1 {
		t.Errorf("over the size cap: %d hits", len(out))
	}
}
