package telegram_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aether/internal/storage/sqlite"
	"aether/internal/telegram"
)

const token = "123:SECRET-token"

// bot stands in for the Bot API: it hands out queued updates and records
// every call made to it.
type bot struct {
	mu      sync.Mutex
	updates []map[string]any
	calls   []call
	offsets []int64
	failing string // a method that fails
	next    int64
}

type call struct {
	method string
	body   map[string]any
}

func (b *bot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+token+"/")
	if !ok {
		http.Error(w, "wrong token", http.StatusUnauthorized)
		return
	}
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	reply := func(result any) { _ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result}) }
	if method == b.failing {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "description": "Bad Request: chat not found"})
		return
	}
	switch method {
	case "getUpdates":
		offset := int64(body["offset"].(float64))
		b.offsets = append(b.offsets, offset)
		var out []map[string]any
		for _, u := range b.updates {
			if int64(u["update_id"].(int)) >= offset {
				out = append(out, u)
			}
		}
		b.updates = nil
		reply(out)
	case "sendMessage":
		b.calls = append(b.calls, call{method, body})
		b.next++
		reply(map[string]any{"message_id": b.next})
	default:
		b.calls = append(b.calls, call{method, body})
		reply(true)
	}
}

func (b *bot) message(id int, chat int64, text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updates = append(b.updates, map[string]any{"update_id": id, "message": map[string]any{"text": text, "chat": map[string]any{"id": chat}}})
}

func (b *bot) tap(id int, chat, message int64, data string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updates = append(b.updates, map[string]any{"update_id": id, "callback_query": map[string]any{
		"id": "cb" + data, "data": data, "message": map[string]any{"message_id": message, "chat": map[string]any{"id": chat}}}})
}

// took gives the calls made since the last time, and forgets them.
func (b *bot) took() []call {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.calls
	b.calls = nil
	return out
}

type fixture struct {
	bot     *bot
	bridge  *telegram.Bridge
	store   *sqlite.Store
	pending []telegram.Item
	answers []string
	fail    error
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{bot: &bot{}}
	server := httptest.NewServer(f.bot)
	t.Cleanup(server.Close)
	store, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	f.store = store
	f.bridge = &telegram.Bridge{
		Client:  &telegram.Client{Base: server.URL, Token: func(context.Context) (string, error) { return token, nil }},
		Store:   store,
		Pending: func(context.Context) ([]telegram.Item, error) { return f.pending, nil },
		Answer: func(_ context.Context, key string, approve bool) error {
			if f.fail != nil {
				return f.fail
			}
			word := key + " no"
			if approve {
				word = key + " yes"
			}
			f.answers = append(f.answers, word)
			// Answered: it no longer waits.
			for i, it := range f.pending {
				if it.Key == key {
					f.pending = append(f.pending[:i], f.pending[i+1:]...)
					break
				}
			}
			return nil
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return f
}

func (f *fixture) poll(t *testing.T) {
	t.Helper()
	if err := f.bridge.Poll(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) relay(t *testing.T) {
	t.Helper()
	if err := f.bridge.Relay(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) pair(t *testing.T, chat int64) {
	t.Helper()
	code, _, err := f.bridge.Pair()
	if err != nil {
		t.Fatal(err)
	}
	f.bot.message(1, chat, "/start "+strings.ToLower(code))
	f.poll(t)
	f.bot.took()
}

func TestOnlyTheChatThatSendsTheCodeIsPaired(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	code, until, err := f.bridge.Pair()
	if err != nil || len(code) != 8 || time.Until(until) < 9*time.Minute {
		t.Fatalf("code %q until %v, %v", code, until, err)
	}
	// A wrong code, from anyone, is not answered at all.
	f.bot.message(1, 66, "/start AAAAAAAA")
	f.bot.message(2, 66, "hello")
	f.poll(t)
	if calls := f.bot.took(); len(calls) != 0 {
		t.Fatalf("answered a stranger: %v", calls)
	}
	f.bot.message(3, 42, "/start "+code)
	f.poll(t)
	calls := f.bot.took()
	if len(calls) != 1 || calls[0].body["chat_id"].(float64) != 42 || !strings.HasPrefix(calls[0].body["text"].(string), "Paired.") {
		t.Fatalf("calls %v", calls)
	}
	if chat, offset, _ := f.store.TelegramChat(ctx); chat != 42 || offset != 4 {
		t.Fatalf("chat %d, offset %d", chat, offset)
	}
	// The next read starts after what was read; the code works once.
	f.bot.message(4, 66, code)
	f.poll(t)
	if chat, _, _ := f.store.TelegramChat(ctx); chat != 42 {
		t.Fatalf("a used code paired chat %d", chat)
	}
	if got := f.bot.offsets; got[len(got)-1] != 4 {
		t.Fatalf("offsets %v", got)
	}
	if err := f.bridge.Unpair(ctx); err != nil {
		t.Fatal(err)
	}
	if paired, _ := f.bridge.Paired(ctx); paired {
		t.Fatal("still paired")
	}
}

func TestAWaitingItemIsSentOnceAndAnsweredFromThePhone(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.pending = []telegram.Item{
		{Key: "approval:a1", Line: "Write the file notes/plan.md"},
		{Key: "step:r1:check", Line: "A workflow asks: ok?"},
		{Key: "approval:a2", Line: "Send an email to ana@x.org: Lunch", PageOnly: true},
	}
	// Nothing is sent before a chat is paired.
	f.relay(t)
	if calls := f.bot.took(); len(calls) != 0 {
		t.Fatalf("sent while unpaired: %v", calls)
	}
	f.pair(t, 42)
	f.relay(t)
	f.relay(t)
	calls := f.bot.took()
	if len(calls) != 3 {
		t.Fatalf("sent %d messages, want 3 (once each): %v", len(calls), calls)
	}
	if !strings.Contains(calls[0].body["text"].(string), "Write the file notes/plan.md") || calls[0].body["reply_markup"] == nil {
		t.Errorf("first %v", calls[0].body)
	}
	if calls[2].body["reply_markup"] != nil || !strings.Contains(calls[2].body["text"].(string), "on the Aether page") {
		t.Errorf("a page-only item came with buttons: %v", calls[2].body)
	}

	// Message 1 said "Paired."; row n was sent as message n+1.
	// A tap on a page-only item does nothing but say so.
	f.bot.tap(10, 42, 4, "3:y")
	// A tap from another chat does nothing.
	f.bot.tap(11, 66, 3, "2:y")
	// A button that is not Aether's.
	f.bot.tap(12, 42, 3, "drop table")
	// Approved from the phone.
	f.bot.tap(13, 42, 3, "2:y")
	// Tapped twice: already answered.
	f.bot.tap(14, 42, 3, "2:n")
	f.poll(t)
	if len(f.answers) != 1 || f.answers[0] != "step:r1:check yes" {
		t.Fatalf("answers %v", f.answers)
	}
	var notes []string
	for _, c := range f.bot.took() {
		switch c.method {
		case "answerCallbackQuery":
			notes = append(notes, c.body["text"].(string))
		case "editMessageText":
			notes = append(notes, "edit "+c.body["text"].(string))
		}
	}
	want := []string{"Answer this one on the Aether page.", "This chat is not paired with Aether.", "That button is not Aether's.",
		"edit A workflow asks: ok?\n\nApproved from this phone.", "Approved.", "That is already answered."}
	if strings.Join(notes, "|") != strings.Join(want, "|") {
		t.Fatalf("notes\n%q\nwant\n%q", notes, want)
	}

	// Answered on the page: its message says so, and loses its buttons.
	f.pending = f.pending[1:]
	f.relay(t)
	calls = f.bot.took()
	if len(calls) != 1 || calls[0].method != "editMessageText" || calls[0].body["text"] != "Write the file notes/plan.md\n\nNo longer waiting: answered on the page, or ended unanswered." {
		t.Fatalf("calls %v", calls)
	}
	if open, _ := f.store.OpenTelegram(ctx); len(open) != 1 || open[0].Key != "approval:a2" {
		t.Fatalf("open %v", open)
	}
}

func TestAFailedAnswerLeavesTheItemOpen(t *testing.T) {
	f := newFixture(t)
	f.pending = []telegram.Item{{Key: "approval:a1", Line: "Make the folder x"}}
	f.pair(t, 42)
	f.relay(t)
	f.bot.took()
	f.fail = errors.New("conflict: approval is DENIED")
	f.bot.tap(10, 42, 2, "1:y")
	f.poll(t)
	calls := f.bot.took()
	if len(calls) != 1 || !strings.HasPrefix(calls[0].body["text"].(string), "Not done: conflict") {
		t.Fatalf("calls %v", calls)
	}
	f.fail = nil
	f.bot.tap(11, 42, 2, "1:n")
	f.poll(t)
	if len(f.answers) != 1 || f.answers[0] != "approval:a1 no" {
		t.Fatalf("answers %v", f.answers)
	}
}

func TestAMessageThatCouldNotBeSentIsTriedAgain(t *testing.T) {
	f := newFixture(t)
	f.pending = []telegram.Item{{Key: "approval:a1", Line: "Make the folder x"}}
	f.pair(t, 42)
	f.bot.failing = "sendMessage"
	if err := f.bridge.Relay(context.Background()); err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("relay: %v", err)
	}
	f.bot.failing = ""
	f.relay(t)
	if calls := f.bot.took(); len(calls) != 1 {
		t.Fatalf("calls %v", calls)
	}
}

func TestTheTokenIsNeverInAnError(t *testing.T) {
	c := &telegram.Client{Base: "http://127.0.0.1:1", Token: func(context.Context) (string, error) { return token, nil }}
	_, err := c.Send(context.Background(), 1, "x")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("error %v", err)
	}
}

func TestALineNamesTheToolAndItsTargetOnly(t *testing.T) {
	for _, c := range []struct{ tool, args, want string }{
		{"mail_send", `{"to":"ana@x.org","subject":"Lunch","body":"my secret plans"}`, "Send an email to ana@x.org: Lunch"},
		{"write_file", `{"path":"docs/a.md","content":"private"}`, "Write the file docs/a.md"},
		{"edit_file", `{"path":"a.go","old_text":"x","new_text":"y"}`, "Change the file a.go"},
		{"http_request", `{"method":"post","url":"https://api.example.com/x?token=abc","body":"b"}`, "Send a POST request to api.example.com"},
		{"notes_add", `{"title":"Plan","body":"private"}`, "Make a note: Plan"},
		// The end of a path is where the file is, and nothing hides in it.
		{"write_file", `{"path":"` + strings.Repeat("d/", 100) + `run.sh"}`, "Write the file " + strings.Repeat("d/", 100) + "run.sh"},
		{"write_file", `{"path":"` + strings.Repeat("d", 400) + `/run.sh"}`, "Write the file " + strings.Repeat("d", 150) + "…" + strings.Repeat("d", 143) + "/run.sh"},
		{"write_file", `{"path":"a\u202egnp.sh"}`, `Write the file a\u{202E}gnp.sh`},
		{"remember", `{"fact":"my PIN is 1234"}`, "Remember something for later"},
		{"box__note", `{"text":"x"}`, "Use the tool box__note"},
		{"calendar_add", `not json`, "Add a calendar event: ,"},
	} {
		if got := telegram.Line(c.tool, c.args); got != c.want {
			t.Errorf("%s: %q, want %q", c.tool, got, c.want)
		}
	}
	if !telegram.PageOnly("mail_send", true) || !telegram.PageOnly("box__note", false) || telegram.PageOnly("write_file", true) {
		t.Error("page-only tools")
	}
}

// What waits is sent to the chat paired now, whatever an earlier one was sent,
// and no message of the earlier chat is edited in the new one.
func TestANewChatIsSentWhatStillWaits(t *testing.T) {
	for _, unpair := range []bool{true, false} {
		f := newFixture(t)
		f.pair(t, 42)
		f.pending = []telegram.Item{{Key: "a1", Line: "Make a note: Plan"}}
		f.relay(t)
		if calls := f.bot.took(); len(calls) != 1 {
			t.Fatalf("first chat: %v", calls)
		}
		if unpair {
			if err := f.bridge.Unpair(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		code, _, _ := f.bridge.Pair()
		f.bot.message(9, 77, "/start "+code)
		f.poll(t)
		f.bot.took()
		f.relay(t)
		if calls := f.bot.took(); len(calls) != 1 || calls[0].method != "sendMessage" || calls[0].body["chat_id"].(float64) != 77 {
			t.Fatalf("unpair %v, new chat: %v", unpair, calls)
		}
		f.pending = nil
		f.relay(t)
		if calls := f.bot.took(); len(calls) != 1 {
			t.Errorf("unpair %v, once answered: %v", unpair, calls)
		}
	}
}

// In a group anyone could press the buttons, so one is never paired, and the
// code it has seen no longer works.
func TestAGroupIsNeverPaired(t *testing.T) {
	f := newFixture(t)
	code, _, err := f.bridge.Pair()
	if err != nil {
		t.Fatal(err)
	}
	f.bot.message(1, -100123, "/start "+code)
	f.bot.message(2, 66, "/start "+code)
	f.poll(t)
	if chat, _, _ := f.store.TelegramChat(context.Background()); chat != 0 {
		t.Fatalf("paired %d", chat)
	}
	if calls := f.bot.took(); len(calls) != 1 || !strings.HasPrefix(calls[0].body["text"].(string), "Not paired") {
		t.Errorf("calls %v", calls)
	}
}
