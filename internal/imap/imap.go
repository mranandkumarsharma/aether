// Package imap reads a person's mail from their mail server, such as Gmail's,
// over IMAP. The server does the searching, so a large inbox costs no more than
// a small one.
//
// It only reads. The inbox is opened with EXAMINE, which refuses every change,
// and a message is fetched with PEEK, which does not mark it read. There is no
// command here that sends, moves, marks or deletes.
package imap

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Gmail is the address of Gmail's server.
const Gmail = "imap.gmail.com:993"

// maxPart is how much of a message is fetched: its text comes before its
// attachments, which may be far larger.
const maxPart = 2 << 20

// Reader reads one account's inbox. Each call is a connection of its own.
type Reader struct {
	// Addr is the server's host and port.
	Addr string
	// Login gives the address and password to sign in with, read afresh
	// each time so that a new one is used at once.
	Login func(ctx context.Context) (address, password string, err error)
	// Plain leaves out TLS. Only tests set it.
	Plain bool
	// Now is the time; nil is the clock's.
	Now func() time.Time
}

// Query says which mail to list. Empty words match every mail.
type Query struct {
	From, Subject string
	// Days is how far back to look, and Limit the most to give, the newest.
	Days, Limit int
	Unread      bool
}

// Header is a mail in a list.
type Header struct {
	// UID is the mail's number, which stays the same while it is in the inbox.
	UID           uint32
	Received      time.Time
	From, Subject string
	Read          bool
}

// List is mail found, newest first. Box names the inbox its numbers belong to:
// the same number in another box is another mail.
type List struct {
	Box   string
	Mails []Header
}

// Message is one mail with its text.
type Message struct {
	Header
	To, Text    string
	Attachments []string
}

// ErrNotFound is a number no mail in the inbox has.
var ErrNotFound = errors.New("no such mail in the inbox")

// List finds mail in the inbox.
func (r *Reader) List(ctx context.Context, q Query) (List, error) {
	var out List
	err := r.with(ctx, func(c *conn, box string, _ int) error {
		out.Box = box
		cutoff := r.now().Add(-time.Duration(q.Days) * 24 * time.Hour)
		uids, err := search(c, q, cutoff)
		if err != nil || len(uids) == 0 {
			return err
		}
		// A later mail has a higher number.
		slices.Sort(uids)
		uids = uids[max(0, len(uids)-q.Limit):]
		set := make([]string, len(uids))
		for i, uid := range uids {
			set[i] = strconv.FormatUint(uint64(uid), 10)
		}
		replies, err := c.command("UID FETCH", strings.Join(set, ","), "(UID FLAGS INTERNALDATE BODY.PEEK[HEADER.FIELDS (FROM SUBJECT)])")
		if err != nil {
			return err
		}
		for _, f := range fetched(replies) {
			if _, asked := slices.BinarySearch(uids, f.header.UID); !asked || f.body == "" || f.header.Received.Before(cutoff) {
				continue
			}
			head := parseHead(f.body)
			f.header.From, f.header.Subject = person(head.Get("From")), decoded(head.Get("Subject"))
			out.Mails = append(out.Mails, f.header)
		}
		slices.SortStableFunc(out.Mails, func(a, b Header) int {
			return cmp.Or(b.Received.Compare(a.Received), cmp.Compare(b.UID, a.UID))
		})
		return nil
	})
	return out, err
}

// Read gives one mail of the inbox, by its number. It does not mark it read.
func (r *Reader) Read(ctx context.Context, uid uint32) (Message, error) {
	var out Message
	err := r.with(ctx, func(c *conn, _ string, _ int) error {
		replies, err := c.command("UID FETCH", uid, fmt.Sprintf("(UID FLAGS INTERNALDATE BODY.PEEK[]<0.%d>)", maxPart))
		if err != nil {
			return err
		}
		for _, f := range fetched(replies) {
			if f.header.UID == uid && f.body != "" {
				out = parse(f.body)
				out.UID, out.Received, out.Header.Read = uid, f.header.Received, f.header.Read
				return nil
			}
		}
		return ErrNotFound
	})
	return out, err
}

// Check signs in, and gives the address and how many mails the inbox holds.
func (r *Reader) Check(ctx context.Context) (address string, mails int, err error) {
	if address, _, err = r.Login(ctx); err != nil {
		return "", 0, err
	}
	err = r.with(ctx, func(_ *conn, _ string, n int) error {
		mails = n
		return nil
	})
	return address, mails, err
}

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// with signs in, opens the inbox for reading only, and runs do.
func (r *Reader) with(ctx context.Context, do func(c *conn, box string, mails int) error) error {
	address, password, err := r.Login(ctx)
	if err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(r.Addr)
	if err != nil {
		return fmt.Errorf("the mail server's address %q: %w", r.Addr, err)
	}
	dial := (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	if !r.Plain {
		dial = (&tls.Dialer{NetDialer: &net.Dialer{Timeout: 15 * time.Second},
			Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}).DialContext
	}
	n, err := dial(ctx, "tcp", r.Addr)
	if err != nil {
		return fmt.Errorf("could not reach the mail server: %w", err)
	}
	defer n.Close()
	// Whatever it is waiting for ends when the call does.
	defer context.AfterFunc(ctx, func() { n.Close() })()
	err = session(&conn{net: n, r: bufio.NewReaderSize(n, 32<<10), left: maxReply}, address, password, do)
	if ctx.Err() != nil {
		return fmt.Errorf("the mail server did not answer in time: %w", ctx.Err())
	}
	return err
}

func session(c *conn, address, password string, do func(c *conn, box string, mails int) error) error {
	// The server speaks first.
	if star, err := c.value(0); err != nil || star != word("*") {
		return fmt.Errorf("this is not a mail server, or it closed the connection (%v)", err)
	}
	if hello, err := c.untagged(); err != nil || len(hello.values) == 0 || hello.values[0] != word("OK") {
		return fmt.Errorf("the mail server refused the connection: %s", clip(words(hello.status), 200))
	}
	if _, err := c.command("LOGIN", quote(words(address)), quote(words(password))); err != nil {
		var no *refusal
		if errors.As(err, &no) {
			return &SignInError{clip(words(no.text), 200)}
		}
		return err
	}
	replies, err := c.command("EXAMINE", "INBOX")
	if err != nil {
		return err
	}
	box, mails := address, 0
	for _, r := range replies {
		if at := strings.Index(r.status, "[UIDVALIDITY "); at >= 0 {
			validity, _, _ := strings.Cut(r.status[at+len("[UIDVALIDITY "):], "]")
			box += " " + validity
		}
		if len(r.values) == 2 && r.values[1] == word("EXISTS") {
			mails = int(number(r.values[0]))
		}
	}
	if err := do(c, box, mails); err != nil {
		return err
	}
	// The work is done: say goodbye, and do not wait for an answer.
	_ = c.write("bye LOGOUT\r\n")
	return nil
}

// SignInError is the server refusing the address or the password.
type SignInError struct{ Said string }

func (e *SignInError) Error() string { return "the mail server refused the sign-in: " + e.Said }

// search gives the numbers of the mail that matches, in the server's judgement.
func search(c *conn, q Query, cutoff time.Time) ([]uint32, error) {
	// A server compares days, in a zone of its own: a day earlier is asked
	// for, and the exact time compared here.
	criteria := []any{"SINCE", cutoff.UTC().AddDate(0, 0, -1).Format("2-Jan-2006")}
	if q.Unread {
		criteria = append(criteria, "UNSEEN")
	}
	charset := false
	for _, f := range [][2]string{{"FROM", words(q.From)}, {"SUBJECT", words(q.Subject)}} {
		if f[1] == "" {
			continue
		}
		if strings.IndexFunc(f[1], func(r rune) bool { return r > 126 }) >= 0 {
			charset = true
			criteria = append(criteria, f[0], literal(f[1]))
		} else {
			criteria = append(criteria, f[0], quote(f[1]))
		}
	}
	command := []any{"UID SEARCH"}
	if charset {
		command = append(command, "CHARSET UTF-8")
	}
	replies, err := c.command(append(command, criteria...)...)
	if err != nil {
		return nil, err
	}
	var uids []uint32
	for _, r := range replies {
		if len(r.values) == 0 || r.values[0] != word("SEARCH") {
			continue
		}
		for _, v := range r.values[1:] {
			if uid := number(v); uid > 0 {
				uids = append(uids, uid)
			}
		}
	}
	return uids, nil
}

// words is text on one line, with no control characters: nothing in it can end
// a command and begin another.
func words(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r <= ' ' || r == 127 }), " ")
}

func number(v any) uint32 {
	w, _ := v.(word)
	n, err := strconv.ParseUint(string(w), 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

type found struct {
	header Header
	body   string
}

// fetched reads the replies to a fetch. A server may add replies of its own
// about other mail; those have no body.
func fetched(replies []reply) []found {
	var out []found
	for _, r := range replies {
		if len(r.values) != 3 || r.values[1] != word("FETCH") {
			continue
		}
		pairs, _ := r.values[2].([]any)
		var f found
		for i := 0; i+1 < len(pairs); i += 2 {
			name, _ := pairs[i].(word)
			switch text, _ := pairs[i+1].(string); {
			case name == "UID":
				f.header.UID = number(pairs[i+1])
			case name == "INTERNALDATE":
				f.header.Received, _ = time.Parse("2-Jan-2006 15:04:05 -0700", strings.TrimSpace(text))
			case name == "FLAGS":
				flags, _ := pairs[i+1].([]any)
				f.header.Read = slices.ContainsFunc(flags, func(v any) bool {
					w, _ := v.(word)
					return strings.EqualFold(string(w), `\Seen`)
				})
			case strings.HasPrefix(string(name), "BODY["):
				f.body = text
			}
		}
		out = append(out, f)
	}
	return out
}
