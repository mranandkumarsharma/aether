package imap

import (
	"bufio"
	"strings"
	"testing"
)

// Whatever a server sends, reading it ends, without a panic.
func FuzzReplies(f *testing.F) {
	for _, s := range []string{
		"* 1 FETCH (UID 5 FLAGS (\\Seen) INTERNALDATE \"22-Dec-2026 08:15:00 +0000\" BODY[HEADER.FIELDS (FROM SUBJECT)] {5}\r\nhello)\r\na1 OK done\r\n",
		"* SEARCH 1 2 3\r\na1 OK\r\n", "* OK [UIDVALIDITY 1] \"x\r\na1 NO x\r\n", "a1 BAD\r\n", "+ x\r\n", "((((\"\\", "{3}\r\nab",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		c := &conn{r: bufio.NewReader(strings.NewReader(s)), left: 1 << 16}
		if replies, _, err := c.until("a1", false); err == nil {
			fetched(replies)
		}
	})
}

// Whatever a mail holds, it is read without a panic, and nothing unseen is left
// in it.
func FuzzMail(f *testing.F) {
	for _, s := range []string{
		"From: a\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/html\r\n\r\n<p>x\r\n--b--",
		"Subject: =?x?B?//?=\r\nContent-Type: text/plain; charset=iso-2022-jp\r\nContent-Transfer-Encoding: base64\r\n\r\n!!!", "\r\n\r\n", ":", " x\r\nA: b",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		m := parse(s)
		parseHead(s)
		for _, text := range append([]string{m.Text, m.From, m.To, m.Subject}, m.Attachments...) {
			if strings.ContainsAny(text, "\u200b\x00\x1b") {
				t.Fatalf("%q", text)
			}
		}
	})
}
