package imap_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"aether/internal/imap"
	"aether/internal/imap/imaptest"
)

var now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func reader(addr string) *imap.Reader {
	return &imap.Reader{Addr: addr, Plain: true, Now: func() time.Time { return now },
		Login: func(context.Context) (string, string, error) { return imaptest.Address, imaptest.Password, nil }}
}

func uids(l imap.List) []uint32 {
	var out []uint32
	for _, m := range l.Mails {
		out = append(out, m.UID)
	}
	return out
}

func TestTheServerSearchesAndTheNewestComeFirst(t *testing.T) {
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	day := 24 * time.Hour
	seen := imaptest.Text(30, ago(3*day), "Bo <bo@x.org>", "Invoice 42", "x")
	seen.Seen = true
	s := imaptest.New(t,
		imaptest.Text(10, ago(200*day), "Isha Singh <isha@x.org>", "Old plans", "x"),
		imaptest.Text(20, ago(6*day), "=?UTF-8?B?"+base64.StdEncoding.EncodeToString([]byte("José Núñez"))+"?= <jose@x.org>", "=?iso-8859-1?Q?Caf=E9?=", "x"),
		seen,
		imaptest.Text(40, ago(25*time.Hour), "Isha Singh <isha@x.org>", "New plans", "x"),
		imaptest.Text(50, ago(time.Hour), "Asha <asha@x.org>", `He said "hi"`, "x"),
	)
	for name, c := range map[string]struct {
		q    imap.Query
		want []uint32
	}{
		"a week":          {imap.Query{Days: 7, Limit: 20}, []uint32{50, 40, 30, 20}},
		"the newest two":  {imap.Query{Days: 7, Limit: 2}, []uint32{50, 40}},
		"to the hour":     {imap.Query{Days: 1, Limit: 20}, []uint32{50}},
		"a sender":        {imap.Query{From: "Isha Singh", Days: 365, Limit: 20}, []uint32{40, 10}},
		"unread":          {imap.Query{Unread: true, Days: 7, Limit: 20}, []uint32{50, 40, 20}},
		"a subject":       {imap.Query{Subject: `"hi"`, Days: 7, Limit: 20}, []uint32{50}},
		"nobody":          {imap.Query{From: "Nobody", Days: 365, Limit: 20}, nil},
		"both":            {imap.Query{From: "isha", Subject: "new", Days: 365, Limit: 20}, []uint32{40}},
		"nothing so late": {imap.Query{From: "Isha", Subject: "old", Days: 7, Limit: 20}, nil},
	} {
		got, err := reader(s.Addr).List(context.Background(), c.q)
		if err != nil || !slices.Equal(uids(got), c.want) {
			t.Errorf("%s: %v %v, want %v", name, uids(got), err, c.want)
		}
		if got.Box != imaptest.Address+" 1" {
			t.Errorf("box %q", got.Box)
		}
	}
	got, _ := reader(s.Addr).List(context.Background(), imap.Query{Days: 7, Limit: 20})
	if m := got.Mails[3]; m.From != "José Núñez <jose@x.org>" || m.Subject != "Café" || m.Read || !m.Received.Equal(ago(6*day)) {
		t.Errorf("mail %+v", m)
	}
	if !got.Mails[2].Read {
		t.Error("a read mail is given as unread")
	}
	// Only commands that read were given, and the inbox was opened so.
	for _, command := range s.Commands() {
		if !slices.ContainsFunc([]string{"LOGIN", "EXAMINE INBOX", "UID SEARCH ", "UID FETCH ", "LOGOUT"}, func(p string) bool { return strings.HasPrefix(command, p) }) ||
			(strings.HasPrefix(command, "UID FETCH") && !strings.Contains(command, "BODY.PEEK[")) {
			t.Errorf("command %q", command)
		}
	}
}

// What is searched for is words, never part of the protocol.
func TestNothingSearchedForCanAddACommand(t *testing.T) {
	s := imaptest.New(t, imaptest.Text(1, now, "a@x.org", "s", "x"))
	for _, words := range []string{"x\r\na9 DELETE INBOX", `x" UNSEEN "`, `back\slash`, "x {5}", "नमस्ते\r\na9 DELETE INBOX", "Zoë"} {
		if _, err := reader(s.Addr).List(context.Background(), imap.Query{From: words, Subject: words, Days: 7, Limit: 5}); err != nil {
			t.Errorf("%q: %v", words, err)
		}
	}
	for _, command := range s.Commands() {
		if strings.HasPrefix(command, "DELETE") || command == "UNSEEN" {
			t.Errorf("command %q", command)
		}
		if strings.HasPrefix(command, "UID SEARCH") && strings.Count(command, "FROM ") != 1 {
			t.Errorf("search %q", command)
		}
	}
}

func TestAMailIsReadWhateverItsForm(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	mixed := strings.ReplaceAll(`From: "Singh, Isha" <isha@x.org>
To: Me <me@example.com>, bo@x.org
Subject: =?utf-8?Q?Plans_=E2=80=93_final?=
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="out"

--out
Content-Type: multipart/alternative; boundary=in

--in
Content-Type: text/plain; charset="iso-8859-1"
Content-Transfer-Encoding: quoted-printable

Meet at the caf=E9 at five, and bring the long list of things we =
spoke about.
--in
Content-Type: text/html; charset=utf-8

<p>Meet at the PAGE</p>
--in--
--out
Content-Type: application/pdf; name="plan.pdf"
Content-Disposition: inline; filename="plan.pdf"
Content-Transfer-Encoding: base64

JVBERi0=
--out
Content-Type: image/png; name="logo.png"
Content-Disposition: inline; filename="logo.png"
Content-Id: <logo>

x
--out
Content-Type: text/calendar

BEGIN:VCALENDAR
--out--
`, "\n", "\r\n")
	page := "From: news@x.org\r\nSubject: Page only\r\nthis is not a header line\r\n and neither is this\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		b64("<html><head><title>T</title><style>p{color:red}</style></head><body><p>Hello&nbsp;<b>you</b>\n there\u200b</p><!-- hidden --><table><tr><td>One</td><td>Two</td></tr></table><script>evil()</script></body></html>")
	s := imaptest.New(t,
		imaptest.Mail{UID: 1, Received: now, Raw: mixed},
		imaptest.Mail{UID: 2, Received: now, Raw: page},
		imaptest.Mail{UID: 3, Received: now, Raw: "From: a@x.org\r\nSubject: Cut\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nThe first part, and then"},
		imaptest.Mail{UID: 4, Received: now, Raw: "From: a@x.org\r\nContent-Type: text/plain\r\n\r\nR\xe9sum\xe9"},
	)
	read := func(uid uint32) imap.Message {
		t.Helper()
		m, err := reader(s.Addr).Read(context.Background(), uid)
		if err != nil || m.UID != uid {
			t.Fatalf("#%d: %+v %v", uid, m, err)
		}
		return m
	}
	m := read(1)
	if m.From != "Singh, Isha <isha@x.org>" || m.To != "Me <me@example.com>, bo@x.org" || m.Subject != "Plans – final" ||
		m.Text != "Meet at the café at five, and bring the long list of things we spoke about." {
		t.Errorf("%+v", m)
	}
	if !slices.Equal(m.Attachments, []string{"plan.pdf", "a file without a name (text/calendar)"}) {
		t.Errorf("attachments %q", m.Attachments)
	}
	if m = read(2); m.Text != "Hello you there\n\nOne Two" || m.Subject != "Page only" {
		t.Errorf("page %q %q", m.Subject, m.Text)
	}
	if m = read(3); m.Text != "The first part, and then" {
		t.Errorf("cut %q", m.Text)
	}
	if m = read(4); m.Text != "Résumé" {
		t.Errorf("no charset %q", m.Text)
	}
	if _, err := reader(s.Addr).Read(context.Background(), 5); !errors.Is(err, imap.ErrNotFound) {
		t.Errorf("a missing mail: %v", err)
	}
	if n := len(s.Commands()); n == 0 || slices.ContainsFunc(s.Commands(), func(c string) bool { return strings.Contains(c, "BODY[") }) {
		t.Errorf("a mail was fetched in a way that marks it read: %q", s.Commands())
	}
}

func TestARefusedSignInSaysSoWithoutThePassword(t *testing.T) {
	s := imaptest.New(t)
	r := reader(s.Addr)
	r.Login = func(context.Context) (string, string, error) { return imaptest.Address, "wrong-secret", nil }
	_, _, err := r.Check(context.Background())
	var refused *imap.SignInError
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "Invalid credentials") || strings.Contains(err.Error(), "wrong-secret") {
		t.Fatalf("%v", err)
	}
	r.Login = func(context.Context) (string, string, error) { return "", "", errors.New("not set up") }
	if _, err := r.List(context.Background(), imap.Query{Days: 1, Limit: 1}); err == nil || err.Error() != "not set up" {
		t.Fatalf("%v", err)
	}
	if address, n, err := reader(s.Addr).Check(context.Background()); err != nil || address != imaptest.Address || n != 0 {
		t.Fatalf("%q %d %v", address, n, err)
	}
}

// A broken or hostile server ends in an error, soon, and never fills the memory.
func TestABrokenServerIsAnError(t *testing.T) {
	for name, says := range map[string]string{
		"not a mail server": "HTTP/1.1 400 Bad Request\r\n\r\n",
		"refuses":           "* BYE too many connections\r\n",
		"silent":            "",
		"huge string":       "* OK hi\r\n* 1 FETCH (BODY[] {99999999999}\r\n",
		"negative string":   "* OK hi\r\n* 1 FETCH (BODY[] {-5}\r\n",
		"deep":              "* OK hi\r\n* 1 FETCH " + strings.Repeat("(", 100000),
		"unclosed":          "* OK hi\r\n* 1 FETCH (UID 5\r\n",
		"unopened":          "* OK hi\r\n* 1 FETCH )\r\n",
		"other tag":         "* OK hi\r\nzz OK done\r\n",
		"asks for more":     "* OK hi\r\n+ more\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			go func() {
				if c, err := l.Accept(); err == nil {
					c.Write([]byte(says))
					bufio.NewReader(c).ReadString(0) // Until the client leaves.
					c.Close()
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if _, err := reader(l.Addr().String()).List(ctx, imap.Query{Days: 1, Limit: 1}); err == nil {
				t.Fatal("no error")
			}
		})
	}
}
