package imap

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
)

// Bounds on what a server may send, so that a broken or hostile one cannot
// fill the memory.
const (
	maxLiteral = 4 << 20  // one string sent with its length
	maxReply   = 16 << 20 // everything one command brings back
	maxDepth   = 12       // lists inside lists
)

// conn speaks the IMAP protocol (RFC 3501) on one connection, one command at a
// time.
type conn struct {
	net  net.Conn
	r    *bufio.Reader
	tag  int
	left int // bytes the current command may still bring back
}

// refusal is a command the server did not carry out.
type refusal struct{ text string }

func (e *refusal) Error() string { return "the mail server said: " + e.text }

// literal is an argument sent with its length, for text that is not ASCII.
type literal string

// reply is one untagged response, such as * 5 FETCH (...): its values, or for a
// status, its text.
type reply struct {
	values []any
	status string
}

// word is a value written as it is: a name, a number, or a flag. Strings,
// quoted or sent with their length, are string.
type word string

// quote writes text as a quoted string. It holds no control characters: words
// has taken them out.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// command sends a command and reads until its result. parts are joined by
// spaces; a literal is sent once the server asks for it.
func (c *conn) command(parts ...any) ([]reply, error) {
	c.tag++
	c.left = maxReply
	tag := "a" + strconv.Itoa(c.tag)
	var out []reply
	line := tag
	for _, p := range parts {
		lit, ok := p.(literal)
		if !ok {
			line += " " + fmt.Sprint(p)
			continue
		}
		if err := c.write(line + " {" + strconv.Itoa(len(lit)) + "}\r\n"); err != nil {
			return nil, err
		}
		more, _, err := c.until(tag, true)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
		line = string(lit)
	}
	if err := c.write(line + "\r\n"); err != nil {
		return nil, err
	}
	more, result, err := c.until(tag, false)
	if err != nil {
		return nil, err
	}
	out = append(out, more...)
	if kind, rest, _ := strings.Cut(result, " "); !strings.EqualFold(kind, "OK") {
		return out, &refusal{rest}
	}
	return out, nil
}

func (c *conn) write(s string) error {
	_, err := io.WriteString(c.net, s)
	return err
}

// until reads replies to the result of the command with the tag, or, if asked,
// to the server's word that it is ready for more.
func (c *conn) until(tag string, ready bool) ([]reply, string, error) {
	var out []reply
	for {
		first, err := c.value(0)
		if err != nil {
			return nil, "", err
		}
		switch first {
		case word("+"):
			if _, err := c.rest(); err != nil {
				return nil, "", err
			}
			if !ready {
				return nil, "", errors.New("the mail server asked for more, unasked")
			}
			return out, "", nil
		case word("*"):
			r, err := c.untagged()
			if err != nil {
				return nil, "", err
			}
			out = append(out, r)
		case word(tag):
			result, err := c.rest()
			if err != nil {
				return nil, "", err
			}
			if ready {
				return nil, "", &refusal{result}
			}
			return out, result, nil
		default:
			return nil, "", errors.New("the mail server's reply could not be read")
		}
	}
}

// untagged reads a reply after its star.
func (c *conn) untagged() (reply, error) {
	var r reply
	for {
		v, err := c.value(0)
		if err == errEnd {
			return r, nil
		}
		if err != nil {
			return r, err
		}
		r.values = append(r.values, v)
		if len(r.values) == 1 {
			// A status ends in words for a person, which are not values.
			if w, ok := v.(word); ok {
				switch strings.ToUpper(string(w)) {
				case "OK", "NO", "BAD", "BYE", "PREAUTH":
					r.status, err = c.rest()
					return r, err
				}
			}
		}
	}
}

// errEnd is the end of a line, or of a list.
var errEnd = errors.New("end")

func (c *conn) read() (byte, error) {
	if c.left--; c.left < 0 {
		return 0, errors.New("the mail server sent too much")
	}
	return c.r.ReadByte()
}

// rest is what remains of a line.
func (c *conn) rest() (string, error) {
	var b strings.Builder
	for {
		ch, err := c.read()
		if err != nil {
			return "", err
		}
		if ch == '\n' {
			return strings.TrimSpace(b.String()), nil
		}
		b.WriteByte(ch)
	}
}

// value reads one value: a word, a string, or a list. It gives errEnd at the end
// of the line or list it is in.
func (c *conn) value(depth int) (any, error) {
	ch, err := c.read()
	for err == nil && (ch == ' ' || ch == '\r') {
		ch, err = c.read()
	}
	if err != nil {
		return nil, err
	}
	switch ch {
	case '\n', ')':
		if (ch == ')') != (depth > 0) {
			return nil, errors.New("the mail server's reply could not be read")
		}
		return nil, errEnd
	case '(':
		if depth == maxDepth {
			return nil, errors.New("the mail server's reply is nested too deeply")
		}
		list := []any{}
		for {
			v, err := c.value(depth + 1)
			if err == errEnd {
				return list, nil
			}
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
	case '"':
		var b strings.Builder
		for {
			ch, err := c.read()
			switch {
			case err != nil:
				return nil, err
			case ch == '"':
				return b.String(), nil
			case ch == '\\':
				if ch, err = c.read(); err != nil {
					return nil, err
				}
			}
			b.WriteByte(ch)
		}
	case '{':
		return c.counted()
	}
	return c.word(ch)
}

// counted reads a string sent with its length: {5}, a new line, five bytes.
func (c *conn) counted() (string, error) {
	line, err := c.rest()
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSuffix(line, "}"))
	if err != nil || n < 0 {
		return "", errors.New("the mail server's reply could not be read")
	}
	if n > maxLiteral || n > c.left {
		return "", errors.New("the mail server sent too much")
	}
	c.left -= n
	data := make([]byte, n)
	_, err = io.ReadFull(c.r, data)
	return string(data), err
}

// word reads a word that starts with first. One such as
// BODY[HEADER.FIELDS (FROM)] has spaces inside its brackets.
func (c *conn) word(first byte) (word, error) {
	b := []byte{first}
	inside := first == '['
	for {
		next, err := c.r.Peek(1)
		if err != nil {
			return "", err
		}
		ch := next[0]
		if ch == '\r' || ch == '\n' || (!inside && (ch == ' ' || ch == '(' || ch == ')')) {
			return word(b), nil
		}
		if _, err := c.read(); err != nil {
			return "", err
		}
		switch ch {
		case '[':
			inside = true
		case ']':
			inside = false
		}
		b = append(b, ch)
	}
}
