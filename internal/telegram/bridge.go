package telegram

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Item is something waiting for the owner: an agent's call to approve, or a
// workflow's approval step.
type Item struct {
	// Key names it for Answer, such as approval:<id> or step:<run>:<step>.
	Key  string
	Line string
	// PageOnly items are told, with no buttons: they are answered on the page.
	PageOnly bool
}

// Sent is a message the bridge sent for an item.
type Sent struct {
	Row     int64
	Key     string
	Line    string
	Message int64
}

// Store keeps the paired chat, how far its updates have been read, and what
// was sent, so a restart neither sends an item twice nor reads a tap twice.
type Store interface {
	TelegramChat(ctx context.Context) (chat, offset int64, err error)
	// SetTelegramChat pairs a chat, or none for 0. What was sent to another
	// chat before is forgotten, so what still waits is sent to this one.
	SetTelegramChat(ctx context.Context, chat int64) error
	SetTelegramOffset(ctx context.Context, offset int64) error
	// ClaimTelegram records that an item is to be sent; fresh is false if it
	// was claimed before.
	ClaimTelegram(ctx context.Context, key, line string) (row int64, fresh bool, err error)
	SetTelegramMessage(ctx context.Context, row, message int64) error
	DropTelegram(ctx context.Context, row int64) error
	TelegramRow(ctx context.Context, row int64) (Sent, bool, error)
	// OpenTelegram lists what was sent and is not yet closed.
	OpenTelegram(ctx context.Context) ([]Sent, error)
	CloseTelegram(ctx context.Context, row int64) error
}

// Bridge relays between Aether and the owner's paired chat.
type Bridge struct {
	Client *Client
	Store  Store
	// Pending lists what waits for the owner now.
	Pending func(ctx context.Context) ([]Item, error)
	// Answer approves or denies an item, as the page would, and records it.
	Answer func(ctx context.Context, key string, approve bool) error
	Log    *slog.Logger
	// Every is how often what waits is looked at.
	Every time.Duration

	mu        sync.Mutex
	code      string
	codeUntil time.Time
	name      string
	now       func() time.Time
}

// pairFor is how long a pairing code may be used.
const pairFor = 10 * time.Minute

func (b *Bridge) clock() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now()
}

// Pair makes a new code; the chat that sends it to the bot becomes the one
// the bridge talks to, in place of any before.
func (b *Bridge) Pair() (string, time.Time, error) {
	raw := make([]byte, 5)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.code = base32.StdEncoding.EncodeToString(raw)
	b.codeUntil = b.clock().Add(pairFor)
	return b.code, b.codeUntil, nil
}

// Unpair forgets the chat, and what was sent to it.
func (b *Bridge) Unpair(ctx context.Context) error {
	return b.Store.SetTelegramChat(ctx, 0)
}

// Paired reports whether a chat is paired.
func (b *Bridge) Paired(ctx context.Context) (bool, error) {
	chat, _, err := b.Store.TelegramChat(ctx)
	return chat != 0, err
}

// takeCode reports whether text is the pairing code, and uses it up.
func (b *Bridge) takeCode(text string) bool {
	text = strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "/start")))
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.code == "" || b.clock().After(b.codeUntil) || subtle.ConstantTimeCompare([]byte(text), []byte(b.code)) != 1 {
		return false
	}
	b.code = ""
	return true
}

// Run listens and relays until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			if err := b.Poll(ctx, 25*time.Second); err != nil && ctx.Err() == nil {
				b.Log.Warn("telegram: could not read the chat", "error", err)
				wait(ctx, 15*time.Second)
			}
		}
	}()
	every := b.Every
	if every <= 0 {
		every = 5 * time.Second
	}
	for ctx.Err() == nil {
		if err := b.Relay(ctx); err != nil && ctx.Err() == nil {
			b.Log.Warn("telegram: could not send what waits", "error", err)
		}
		wait(ctx, every)
	}
	wg.Wait()
}

func wait(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// Poll reads what happened in chats with the bot, waiting up to wait, and
// handles it. Each update is marked read once handled.
func (b *Bridge) Poll(ctx context.Context, wait time.Duration) error {
	_, offset, err := b.Store.TelegramChat(ctx)
	if err != nil {
		return err
	}
	updates, err := b.Client.Updates(ctx, offset, wait)
	if err != nil {
		return err
	}
	for _, u := range updates {
		if err := b.handle(ctx, u); err != nil {
			b.Log.Warn("telegram: could not handle a message", "error", err)
		}
		if err := b.Store.SetTelegramOffset(ctx, u.ID+1); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bridge) handle(ctx context.Context, u Update) error {
	chat, _, err := b.Store.TelegramChat(ctx)
	if err != nil {
		return err
	}
	if u.Callback == "" {
		if u.ChatID != 0 && b.takeCode(u.Text) {
			// A group's number is below zero. Everyone in one could press the
			// buttons, and has now seen the code, which is used up.
			if u.ChatID < 0 {
				_, err := b.Client.Send(ctx, u.ChatID, "Not paired: in a group, anyone could answer for you. Make a new code and send it to me in a chat of our own.")
				return err
			}
			if err := b.Store.SetTelegramChat(ctx, u.ChatID); err != nil {
				return err
			}
			_, err := b.Client.Send(ctx, u.ChatID, "Paired. Aether will send here what waits for you: approvals with buttons, and notifications. "+
				"Sending mail, deleting, commands and web requests are answered on the page only.")
			return err
		}
		// Strangers are not answered at all.
		if chat != 0 && u.ChatID == chat {
			_, err := b.Client.Send(ctx, chat, "I only pass on what waits for you. Answer with the buttons, or on the Aether page.")
			return err
		}
		return nil
	}
	if chat == 0 || u.ChatID != chat {
		return b.Client.Answer(ctx, u.Callback, "This chat is not paired with Aether.")
	}
	row, approve, ok := parseData(u.Data)
	if !ok {
		return b.Client.Answer(ctx, u.Callback, "That button is not Aether's.")
	}
	sent, found, err := b.Store.TelegramRow(ctx, row)
	if err != nil {
		return err
	}
	if !found || sent.Message != u.Message {
		return b.Client.Answer(ctx, u.Callback, "That is already answered.")
	}
	// What the button is for must still be waiting, and may still be
	// answered here: both are asked now, not trusted from when it was sent.
	pending, err := b.Pending(ctx)
	if err != nil {
		return err
	}
	var item *Item
	for i := range pending {
		if pending[i].Key == sent.Key {
			item = &pending[i]
		}
	}
	switch {
	case item == nil:
		if err := b.close(ctx, chat, sent, "Answered elsewhere."); err != nil {
			return err
		}
		return b.Client.Answer(ctx, u.Callback, "That is already answered.")
	case item.PageOnly:
		return b.Client.Answer(ctx, u.Callback, "Answer this one on the Aether page.")
	}
	if err := b.Answer(ctx, sent.Key, approve); err != nil {
		return b.Client.Answer(ctx, u.Callback, "Not done: "+clip(err.Error(), 150))
	}
	word := "Denied"
	if approve {
		word = "Approved"
	}
	if err := b.close(ctx, chat, sent, word+" from this phone."); err != nil {
		return err
	}
	return b.Client.Answer(ctx, u.Callback, word+".")
}

// close marks a sent item done and says how, in place of its buttons.
func (b *Bridge) close(ctx context.Context, chat int64, s Sent, how string) error {
	if err := b.Store.CloseTelegram(ctx, s.Row); err != nil {
		return err
	}
	if s.Message == 0 {
		return nil
	}
	return b.Client.Edit(ctx, chat, s.Message, s.Line+"\n\n"+how)
}

// data is what a button carries: the sent row, and y or n.
func data(row int64, approve bool) string {
	if approve {
		return itoa(row) + ":y"
	}
	return itoa(row) + ":n"
}

func parseData(s string) (int64, bool, bool) {
	n, yn, ok := strings.Cut(s, ":")
	row, err := strconv.ParseInt(n, 10, 64)
	if !ok || err != nil || row <= 0 || (yn != "y" && yn != "n") {
		return 0, false, false
	}
	return row, yn == "y", true
}

// Relay sends each new item once, and closes the messages of items answered
// elsewhere. An item is claimed before it is sent, so a crash may lose a
// message but never send one twice.
func (b *Bridge) Relay(ctx context.Context) error {
	chat, _, err := b.Store.TelegramChat(ctx)
	if err != nil || chat == 0 {
		return err
	}
	items, err := b.Pending(ctx)
	if err != nil {
		return err
	}
	waiting := map[string]bool{}
	var failures []error
	for _, it := range items {
		waiting[it.Key] = true
		row, fresh, err := b.Store.ClaimTelegram(ctx, it.Key, it.Line)
		if err != nil {
			return err
		}
		if !fresh {
			continue
		}
		text := "Aether asks: " + it.Line
		var buttons []Button
		if it.PageOnly {
			text += "\n\nAnswer this one on the Aether page."
		} else {
			buttons = []Button{{"Approve", data(row, true)}, {"Deny", data(row, false)}}
		}
		message, err := b.Client.Send(ctx, chat, text, buttons...)
		if err != nil {
			// Not sent: it is tried again at the next look.
			failures = append(failures, err)
			if err := b.Store.DropTelegram(ctx, row); err != nil {
				return err
			}
			continue
		}
		if err := b.Store.SetTelegramMessage(ctx, row, message); err != nil {
			return err
		}
	}
	open, err := b.Store.OpenTelegram(ctx)
	if err != nil {
		return err
	}
	for _, s := range open {
		if !waiting[s.Key] {
			if err := b.close(ctx, chat, s, "No longer waiting: answered on the page, or ended unanswered."); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}

// BotName is the bot's username, asked of Telegram once.
func (b *Bridge) BotName(ctx context.Context) (string, error) {
	b.mu.Lock()
	name := b.name
	b.mu.Unlock()
	if name != "" {
		return name, nil
	}
	name, err := b.Client.Name(ctx)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	b.name = name
	b.mu.Unlock()
	return name, nil
}

// ErrNotPaired is what Notify gives when no chat is paired.
var ErrNotPaired = errors.New("no Telegram chat is paired: run aether telegram pair")

// Notify sends a notification to the paired chat. It is sent only when a
// step asked for it: what it says leaves the Mac.
func (b *Bridge) Notify(ctx context.Context, title, message string) error {
	chat, _, err := b.Store.TelegramChat(ctx)
	if err != nil {
		return err
	}
	if chat == 0 {
		return ErrNotPaired
	}
	_, err = b.Client.Send(ctx, chat, title+"\n"+message)
	return err
}
