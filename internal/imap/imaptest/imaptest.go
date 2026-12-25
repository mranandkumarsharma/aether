// Package imaptest is a stand-in mail server for tests. It answers in the form
// Gmail does, knows only the commands that read, and notes every one it is
// given, so that a test can see nothing else was asked.
package imaptest

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Address and Password are the login it takes.
const (
	Address  = "me@example.com"
	Password = "abcdefghijklmnop"
)

// Mail is one mail in the inbox.
type Mail struct {
	UID      uint32
	Received time.Time
	Seen     bool
	Raw      string
}

// Server is the stand-in.
type Server struct {
	Addr string
	// AnyLogin takes every address and password.
	AnyLogin bool

	mu       sync.Mutex
	validity int
	mails    []Mail
	commands []string
}

// New starts a server with some mail, which stops with the test.
func New(t testing.TB, mails ...Mail) *Server {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s := &Server{Addr: l.Addr().String(), validity: 1, mails: mails}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

// Commands are those given so far, without their tags, a login without its words.
func (s *Server) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.commands)
}

var size = regexp.MustCompile(`\{(\d+)\}$`)

func (s *Server) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(format string, args ...any) { fmt.Fprintf(c, format+"\r\n", args...) }
	say("* OK Gimap ready for requests from 127.0.0.1 x1")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		// A string sent with its length is put in the line as a quoted one.
		for {
			m := size.FindStringSubmatch(line)
			if m == nil {
				break
			}
			say("+ go ahead")
			n, _ := strconv.Atoi(m[1])
			data := make([]byte, n)
			if _, err := io.ReadFull(r, data); err != nil {
				return
			}
			more, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSuffix(line, m[0]) + strconv.Quote(string(data)) + strings.TrimRight(more, "\r\n")
		}
		tag, command, _ := strings.Cut(line, " ")
		s.answer(say, c, tag, command)
	}
}

func (s *Server) answer(say func(string, ...any), c io.Writer, tag, command string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	noted := command
	if strings.HasPrefix(command, "LOGIN ") {
		noted = "LOGIN"
	}
	s.commands = append(s.commands, noted)
	switch {
	case noted == "LOGIN":
		if !s.AnyLogin && command != fmt.Sprintf("LOGIN %q %q", Address, Password) {
			say("%s NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)", tag)
			return
		}
		say(`* CAPABILITY IMAP4rev1 UNSELECT IDLE NAMESPACE QUOTA ID XLIST CHILDREN X-GM-EXT-1 UIDPLUS COMPRESS=DEFLATE ENABLE MOVE`)
		say("%s OK %s authenticated (Success)", tag, Address)
	case command == "EXAMINE INBOX":
		say(`* FLAGS (\Answered \Flagged \Draft \Deleted \Seen $NotPhishing $Phishing)`)
		say(`* OK [PERMANENTFLAGS ()] Flags permitted.`)
		say(`* OK [UIDVALIDITY %d] UIDs valid.`, s.validity)
		say(`* %d EXISTS`, len(s.mails))
		say(`* 0 RECENT`)
		say(`* OK [UIDNEXT 99999] Predicted next UID.`)
		say(`%s OK [READ-ONLY] INBOX selected. (Success)`, tag)
	case strings.HasPrefix(command, "UID SEARCH "):
		var b strings.Builder
		for _, m := range s.mails {
			if matches(m, command) {
				fmt.Fprintf(&b, " %d", m.UID)
			}
		}
		say("* SEARCH%s", b.String())
		say("%s OK SEARCH completed (Success)", tag)
	case strings.HasPrefix(command, "UID FETCH "):
		set, items, _ := strings.Cut(strings.TrimPrefix(command, "UID FETCH "), " ")
		// Other programs change flags meanwhile, and a server says so.
		say(`* 1 FETCH (FLAGS (\Seen))`)
		for i, m := range s.mails {
			if !slices.Contains(strings.Split(set, ","), strconv.Itoa(int(m.UID))) {
				continue
			}
			flags := ""
			if m.Seen {
				flags = `\Seen`
			}
			name, body := "BODY[]<0>", m.Raw
			if strings.Contains(items, "HEADER.FIELDS") {
				name, body = "BODY[HEADER.FIELDS (FROM SUBJECT)]", fields(m.Raw, "From", "Subject")+"\r\n"
			}
			fmt.Fprintf(c, "* %d FETCH (UID %d INTERNALDATE \"%s\" FLAGS (%s) %s {%d}\r\n%s)\r\n", i+1, m.UID,
				m.Received.UTC().Format("02-Jan-2006 15:04:05 -0700"), flags, name, len(body), body)
		}
		say("%s OK Success", tag)
	case command == "LOGOUT":
		say("* BYE LOGOUT Requested")
		say("%s OK 73 good day (Success)", tag)
	default:
		say("%s BAD Unknown command", tag)
	}
}

var criterion = regexp.MustCompile(`(SINCE) (\S+)|(UNSEEN)|(FROM|SUBJECT) ("(?:[^"\\]|\\.)*")`)

// matches searches as Gmail does: each word, in any case.
func matches(m Mail, command string) bool {
	for _, c := range criterion.FindAllStringSubmatch(command, -1) {
		switch {
		case c[1] != "":
			since, err := time.Parse("2-Jan-2006", c[2])
			if err != nil || m.Received.UTC().Before(since) {
				return false
			}
		case c[3] != "":
			if m.Seen {
				return false
			}
		default:
			want, _ := strconv.Unquote(c[5])
			head := strings.ToLower(fields(m.Raw, c[4]))
			for _, w := range strings.Fields(strings.ToLower(want)) {
				if !strings.Contains(head, w) {
					return false
				}
			}
		}
	}
	return true
}

// fields are the lines of a mail's header with these names.
func fields(raw string, names ...string) string {
	head, _, _ := strings.Cut(raw, "\r\n\r\n")
	var b strings.Builder
	for _, line := range strings.Split(head, "\r\n") {
		name, _, _ := strings.Cut(line, ":")
		if slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) {
			b.WriteString(line + "\r\n")
		}
	}
	return b.String()
}

// Text is a plain mail.
func Text(uid uint32, received time.Time, from, subject, text string) Mail {
	return Mail{UID: uid, Received: received, Raw: "From: " + from + "\r\nTo: Me <" + Address + ">\r\nSubject: " + subject +
		"\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + strings.ReplaceAll(text, "\n", "\r\n") + "\r\n"}
}
