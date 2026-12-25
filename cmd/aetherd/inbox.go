package main

import (
	"context"
	"errors"
	"os"

	"aether/internal/imap"
	"aether/internal/security"
	"aether/internal/tools/mail"
)

// inbox is the owner's mail, read from their mail server: Gmail's, or the one
// at AETHER_IMAP_ADDR. It signs in only when mail is read, so the login may be
// added while Aether runs.
//
// Under the automated tests it reads only the stand-in server at
// AETHER_IMAP_ADDR, and is an empty inbox without one: the Keychain is never
// opened.
func inbox() mail.Inbox {
	addr := os.Getenv("AETHER_IMAP_ADDR")
	if os.Getenv("AETHER_TEST_MODELS") == "1" {
		if addr == "" {
			return noInbox{}
		}
		return &imap.Reader{Addr: addr, Plain: true, Login: func(context.Context) (string, string, error) {
			return "test@example.com", "test", nil
		}}
	}
	if addr == "" {
		addr = imap.Gmail
	}
	return &imap.Reader{Addr: addr, Login: security.MailLogin}
}

// noInbox is an inbox with no mail.
type noInbox struct{}

func (noInbox) List(context.Context, imap.Query) (imap.List, error) {
	return imap.List{Box: "test"}, nil
}
func (noInbox) Read(context.Context, uint32) (imap.Message, error) {
	return imap.Message{}, errors.New("test: there is no mail")
}
