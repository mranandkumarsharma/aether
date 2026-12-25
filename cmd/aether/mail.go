package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"aether/internal/imap"
	"aether/internal/security"
)

// runMail checks that the owner's mail can be read: it signs in and counts, and
// reads no mail.
func runMail(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] != "check" {
		return errors.New("usage: aether mail check")
	}
	addr := os.Getenv("AETHER_IMAP_ADDR")
	if addr == "" {
		addr = imap.Gmail
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	begun := time.Now()
	address, mails, err := (&imap.Reader{Addr: addr, Login: security.MailLogin}).Check(ctx)
	var refused *imap.SignInError
	if errors.As(err, &refused) {
		return fmt.Errorf("%w. Gmail takes an app password here, not your own: make a new one at https://myaccount.google.com/apppasswords, "+
			"then run: security add-generic-password -U -s %s -a %s -w", refused, security.MailItem, printable(address))
	}
	if err != nil {
		return err
	}
	fmt.Printf("Mail can be read: %s, %d mails in the inbox (%.1f s). None was opened.\n", printable(address), mails, time.Since(begun).Seconds())
	return nil
}
