package search

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// kind is how a file is split.
type kind int

const (
	prose    kind = iota // paragraphs
	markdown             // # headings, then paragraphs
	org                  // * headings, then paragraphs
	code                 // blank-line-separated blocks
	table                // rows, each passage repeating the header
)

// Passage sizes, in bytes: about 250 to 400 tokens, at most about 500.
const (
	target  = 1400
	longest = 2000
	// overlapAtMost is the longest line carried into the next passage, so
	// that an answer across a boundary is still found.
	overlapAtMost = 300
)

// ErrNotText is returned for content that is not UTF-8 text.
var ErrNotText = errors.New("it is not UTF-8 text")

type line struct {
	n, at int // number from 1; byte offset
	text  string
}

// block is lines that belong together: a paragraph, a code block, a row, or
// a heading. heading is the heading path in force from its start.
type block struct {
	lines   []line
	heading string
	// section says it starts a section: a passage never runs across one.
	section bool
}

// Split cuts a file's content into passages, by its structure.
func Split(path string, content []byte) ([]Passage, error) {
	if !readable(content) {
		return nil, ErrNotText
	}
	k := textKinds[strings.ToLower(filepath.Ext(path))]
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	var lines []line
	at := 0
	for i, l := range strings.Split(text, "\n") {
		lines = append(lines, line{n: i + 1, at: at, text: l})
		at += len(l) + 1
	}
	if k == table {
		return pack(tableBlocks(lines), lines, true), nil
	}
	return pack(blocks(lines, k), lines, false), nil
}

// headingLevel says whether a line is a heading, and its level.
func headingLevel(text string, k kind) (int, string) {
	mark := byte('#')
	if k == org {
		mark = '*'
	} else if k != markdown {
		return 0, ""
	}
	n := 0
	for n < len(text) && text[n] == mark {
		n++
	}
	if n == 0 || n > 6 || n >= len(text) || text[n] != ' ' {
		return 0, ""
	}
	return n, strings.TrimSpace(text[n:])
}

func blocks(lines []line, k kind) []block {
	var out []block
	var cur []line
	var stack []string // headings by level
	path := func() string { return strings.Join(nonEmpty(stack), " > ") }
	heading := ""
	flush := func() {
		if len(cur) > 0 {
			out = append(out, block{lines: cur, heading: heading})
			cur = nil
		}
	}
	for _, l := range lines {
		if level, title := headingLevel(l.text, k); level > 0 {
			flush()
			for len(stack) < level {
				stack = append(stack, "")
			}
			stack = append(stack[:level-1], title)
			heading = path()
			out = append(out, block{lines: []line{l}, heading: heading, section: true})
			continue
		}
		if strings.TrimSpace(l.text) == "" {
			flush()
			continue
		}
		if len(cur) == 0 {
			heading = path()
		}
		cur = append(cur, l)
	}
	flush()
	return out
}

func nonEmpty(s []string) []string {
	var out []string
	for _, x := range s {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// tableBlocks makes each row a block; the header is added to each passage.
func tableBlocks(lines []line) []block {
	var out []block
	for _, l := range lines[min(1, len(lines)):] {
		if strings.TrimSpace(l.text) != "" {
			out = append(out, block{lines: []line{l}})
		}
	}
	return out
}

// pack joins blocks into passages near the target size.
func pack(blocks []block, all []line, header bool) []Passage {
	var out []Passage
	var cur []line
	heading := ""
	size := 0
	emit := func() {
		if len(cur) == 0 {
			return
		}
		texts := make([]string, 0, len(cur)+1)
		if header && len(all) > 0 {
			texts = append(texts, all[0].text)
		}
		for _, l := range cur {
			texts = append(texts, l.text)
		}
		p := Passage{Ord: len(out), StartLine: cur[0].n, EndLine: cur[len(cur)-1].n, StartByte: cur[0].at,
			Heading: heading, Text: strings.Join(texts, "\n")}
		sum := sha256.Sum256([]byte(p.Heading + "\x00" + p.Text))
		p.Hash = hex.EncodeToString(sum[:16])
		out = append(out, p)
	}
	// carry starts the next passage with the last line of this one, if short.
	carry := func() {
		last := cur[len(cur)-1]
		emit()
		cur, size = nil, 0
		if len(last.text) <= overlapAtMost && strings.TrimSpace(last.text) != "" && !header {
			cur, size = []line{last}, len(last.text)+1
		}
	}
	for _, b := range blocks {
		if b.section && len(cur) > 0 {
			emit()
			cur, size = nil, 0
		}
		if len(cur) == 0 {
			heading = b.heading
		}
		for _, l := range splitLong(b.lines) {
			if size+len(l.text)+1 > target && len(cur) > 0 && (size >= target/2 || size+len(l.text) > longest) {
				carry()
				if len(cur) == 0 {
					heading = b.heading
				}
			}
			cur = append(cur, l)
			size += len(l.text) + 1
		}
	}
	emit()
	return out
}

// splitLong cuts lines longer than a passage into pieces, between runes.
func splitLong(lines []line) []line {
	var out []line
	for _, l := range lines {
		for len(l.text) > longest {
			cut := longest
			for cut > 0 && !utf8.RuneStart(l.text[cut]) {
				cut--
			}
			out = append(out, line{n: l.n, at: l.at, text: l.text[:cut]})
			l = line{n: l.n, at: l.at + cut, text: l.text[cut:]}
		}
		out = append(out, l)
	}
	return out
}
