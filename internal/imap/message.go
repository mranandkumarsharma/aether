package imap

import (
	"encoding/base64"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/htmlindex"

	"aether/internal/text"
)

const (
	maxText        = 1 << 20 // of one part, once decoded
	maxParts       = 200
	maxNested      = 8
	maxAttachments = 20
)

// parseHead reads a mail's header, as much of it as can be read.
func parseHead(raw string) mail.Header {
	m, err := mail.ReadMessage(strings.NewReader(sane(strings.TrimRight(raw, "\r\n") + "\r\n\r\n")))
	if err != nil {
		return mail.Header{}
	}
	return m.Header
}

var headerLine = regexp.MustCompile(`^[!-9;-~]+:`)

// sane leaves out of a mail's header the lines that are not header lines, for
// one of which the whole mail would otherwise be refused.
func sane(raw string) string {
	var b strings.Builder
	kept := false
	for raw != "" {
		line, rest, _ := strings.Cut(raw, "\n")
		if strings.TrimRight(line, "\r") == "" {
			break
		}
		raw = rest
		if line[0] != ' ' && line[0] != '\t' {
			kept = headerLine.MatchString(line)
		}
		if kept {
			b.WriteString(line + "\n")
		}
	}
	// What is left starts with the empty line that ends the header.
	if raw == "" {
		raw = "\r\n"
	}
	return b.String() + raw
}

// parse reads a mail, of which the end may be missing: a large one is not
// fetched whole.
func parse(raw string) Message {
	m, err := mail.ReadMessage(strings.NewReader(sane(raw)))
	if err != nil {
		return Message{Text: "[The mail's format could not be read.]"}
	}
	out := Message{Header: Header{From: person(m.Header.Get("From")), Subject: decoded(m.Header.Get("Subject"))}, To: person(m.Header.Get("To"))}
	var b body
	b.add(textproto.MIMEHeader(m.Header), m.Body, 0)
	// A mail usually says the same twice, as text and as a page.
	if out.Text = strings.TrimSpace(strings.Join(b.plain, "\n\n")); out.Text == "" {
		out.Text = strings.TrimSpace(strings.Join(b.pages, "\n\n"))
	}
	out.Attachments = b.attached
	return out
}

// body gathers a mail's text and the names of its attachments.
type body struct {
	plain, pages, attached []string
	parts                  int
}

func (b *body) add(h textproto.MIMEHeader, r io.Reader, depth int) {
	if b.parts++; b.parts > maxParts || depth > maxNested {
		return
	}
	kind, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil && kind == "" {
		kind = "text/plain"
	}
	if strings.HasPrefix(kind, "multipart/") {
		if params["boundary"] == "" {
			return
		}
		for parts := multipart.NewReader(r, params["boundary"]); ; {
			// Raw, as the encoding is undone below for every part alike.
			p, err := parts.NextRawPart()
			if err != nil {
				return
			}
			b.add(p.Header, p, depth+1)
			if b.parts > maxParts {
				return
			}
		}
	}
	disposition, more, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	name := more["filename"]
	if name == "" {
		name = params["name"]
	}
	if disposition == "attachment" || name != "" || (kind != "text/plain" && kind != "text/html") {
		// An image inside a page is part of how it looks, not something sent,
		// and an AMP page only says the same again.
		inside := strings.HasPrefix(kind, "image/") && (disposition == "inline" || h.Get("Content-Id") != "")
		if inside || kind == "text/x-amp-html" || len(b.attached) == maxAttachments {
			return
		}
		if name = clip(clean(decoded(name)), 100); name == "" {
			name = "a file without a name (" + clip(clean(kind), 40) + ")"
		}
		b.attached = append(b.attached, name)
		return
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}
	// What was read before an error is kept: the end may be missing.
	data, _ := io.ReadAll(io.LimitReader(r, maxText))
	content := inUTF8(data, params["charset"])
	if kind == "text/html" {
		b.pages = append(b.pages, clean(pageText(content)))
		return
	}
	b.plain = append(b.plain, clean(content))
}

// inUTF8 turns text in a charset a mail names into UTF-8. A mail that names none,
// or a wrong one, is taken as UTF-8 if it is, else as most such mail is.
func inUTF8(data []byte, charset string) string {
	if charset == "" || strings.EqualFold(charset, "utf-8") || strings.EqualFold(charset, "us-ascii") {
		if utf8.Valid(data) {
			return string(data)
		}
		charset = "windows-1252"
	}
	if e, err := htmlindex.Get(charset); err == nil {
		if out, err := e.NewDecoder().Bytes(data); err == nil {
			return string(out)
		}
	}
	return strings.ToValidUTF8(string(data), "�")
}

// headerWords undoes the encoding of header text that is not ASCII.
var headerWords = mime.WordDecoder{CharsetReader: func(charset string, r io.Reader) (io.Reader, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxText))
	return strings.NewReader(inUTF8(data, charset)), err
}}

func decoded(s string) string {
	if out, err := headerWords.DecodeHeader(s); err == nil {
		s = out
	}
	return words(clean(inUTF8([]byte(s), "")))
}

// person is the people a header names, as Name <address>.
func person(s string) string {
	parser := mail.AddressParser{WordDecoder: &headerWords}
	all, err := parser.ParseList(s)
	if err != nil {
		return decoded(s)
	}
	out := make([]string, len(all))
	for i, a := range all {
		if out[i] = a.Address; a.Name != "" {
			out[i] = a.Name + " <" + a.Address + ">"
		}
	}
	return words(clean(strings.Join(out, ", ")))
}

var (
	dropped = regexp.MustCompile(`(?is)<(script|style|title|noscript|svg)\b.*?</(script|style|title|noscript|svg)\s*>|<!--.*?-->`)
	blocks  = regexp.MustCompile(`(?i)</?(p|div|br|li|h[1-6]|tr|table|blockquote)\b[^>]*>`)
	cells   = regexp.MustCompile(`(?i)</t[dh]\s*>`)
	tags    = regexp.MustCompile(`(?s)<[a-zA-Z/!][^>]*>`)
)

// pageText is the words of a mail written as a web page.
func pageText(page string) string {
	page = dropped.ReplaceAllString(page, " ")
	// A new line in a page's source is only a space.
	page = strings.NewReplacer("\r", " ", "\n", " ").Replace(page)
	page = blocks.ReplaceAllString(page, "\n")
	page = cells.ReplaceAllString(page, "  ")
	return html.UnescapeString(tags.ReplaceAllString(page, ""))
}

// clean takes out what cannot be seen, which mail is full of and which can make
// text read differently from what it is, and closes up empty space.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if text.Deceptive(r) {
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\u00a0", " "))
	var out []string
	blank := 0
	for _, line := range strings.Split(s, "\n") {
		if line = strings.Join(strings.Fields(line), " "); line == "" {
			blank++
		} else {
			blank = 0
		}
		if blank < 2 {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
