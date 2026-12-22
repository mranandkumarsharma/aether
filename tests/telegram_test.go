package tests

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// fakeBot stands in for Telegram's Bot API: it queues updates for the daemon
// to read, and keeps what the daemon sent.
type fakeBot struct {
	mu      sync.Mutex
	updates []map[string]any
	nextID  int
	sent    []map[string]any
	edits   []string
}

const botToken = "42:TEST-token"

func (b *fakeBot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+botToken+"/")
	if !ok {
		http.Error(w, "wrong token", http.StatusUnauthorized)
		return
	}
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	reply := func(result any) { _ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result}) }
	switch method {
	case "getMe":
		reply(map[string]any{"username": "aether_test_bot"})
	case "getUpdates":
		out := b.updates
		b.updates = nil
		if out == nil {
			out = []map[string]any{}
		}
		reply(out)
	case "sendMessage":
		b.sent = append(b.sent, body)
		reply(map[string]any{"message_id": len(b.sent)})
	case "editMessageText":
		b.edits = append(b.edits, body["text"].(string))
		reply(true)
	default:
		reply(true)
	}
}

func (b *fakeBot) push(u map[string]any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	u["update_id"] = b.nextID
	b.updates = append(b.updates, u)
}

// sentWith finds a message the daemon sent that contains text.
func (b *fakeBot) sentWith(text string) (map[string]any, int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, m := range b.sent {
		if strings.Contains(m["text"].(string), text) {
			return m, i + 1, true
		}
	}
	return nil, 0, false
}

// buttonData is what a message's button with the label carries.
func buttonData(m map[string]any, label string) string {
	markup, _ := m["reply_markup"].(map[string]any)
	rows, _ := markup["inline_keyboard"].([]any)
	for _, row := range rows {
		for _, b := range row.([]any) {
			if button := b.(map[string]any); button["text"] == label {
				return button["callback_data"].(string)
			}
		}
	}
	return ""
}

// The owner pairs their chat, and approves from it: an agent's call and a
// workflow's approval step. The phone sees a short line, never the body.
func TestApprovingFromTelegram(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the binaries")
	}
	bot := &fakeBot{}
	server := httptest.NewServer(bot)
	defer server.Close()
	bin := t.TempDir()
	build := exec.Command("go", "build", "-o", bin+string(os.PathSeparator), "./cmd/...")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	addr := freeAddr(t)
	env := append(os.Environ(), "AETHER_HOME="+shortHome(t), "AETHER_ADDR="+addr, "AETHER_TEST_MODELS=1",
		"AETHER_TELEGRAM_URL="+server.URL, "AETHER_TELEGRAM_TOKEN="+botToken)
	daemon := exec.Command(filepath.Join(bin, "aetherd"))
	daemon.Env = env
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		daemon.Process.Kill()
		daemon.Wait()
	}()
	waitFor(t, "daemon health", func() bool { return healthy(addr) })
	cli := func(args ...string) (string, error) {
		cmd := exec.Command(filepath.Join(bin, "aether"), args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(args ...string) string {
		out, err := cli(args...)
		if err != nil {
			t.Fatalf("aether %v: %v\n%s", args, err, out)
		}
		return out
	}

	if out := must("telegram", "status"); !strings.Contains(out, "Ready, not paired") {
		t.Fatalf("status: %s", out)
	}
	out := must("telegram", "pair")
	code := regexp.MustCompile(`@aether_test_bot this within 10 minutes: /start ([A-Z2-7]{8})`).FindStringSubmatch(out)
	if code == nil {
		t.Fatalf("pair: %s", out)
	}
	// A stranger's guess is ignored; the owner's chat sends the code.
	bot.push(map[string]any{"message": map[string]any{"text": "/start AAAAAAAA", "chat": map[string]any{"id": 66}}})
	bot.push(map[string]any{"message": map[string]any{"text": "/start " + code[1], "chat": map[string]any{"id": 7}}})
	waitFor(t, "the chat to be paired", func() bool { return strings.Contains(must("telegram", "status"), "Paired") })

	// An agent's call: the phone gets a short line, not the note's text.
	must("agent", "create", "-name", "notetaker", "-model", "fake:call-notes_add", "-tools", "notes_add")
	go cli("run", "notetaker", `{"title":"Plan","body":"the secret plans"}`)
	var note map[string]any
	var noteID int
	waitFor(t, "the approval on the phone", func() bool {
		var ok bool
		note, noteID, ok = bot.sentWith("Make a note: Plan")
		return ok
	})
	if strings.Contains(note["text"].(string), "secret") || note["chat_id"].(float64) != 7 {
		t.Fatalf("message %v", note)
	}
	bot.push(map[string]any{"callback_query": map[string]any{"id": "q1", "data": buttonData(note, "Approve"),
		"message": map[string]any{"message_id": noteID, "chat": map[string]any{"id": 7}}}})
	waitFor(t, "the run to finish", func() bool { return strings.Contains(must("execution", "list"), "COMPLETED") })

	// A workflow's approval step, approved from the phone: the run goes on.
	file := filepath.Join(t.TempDir(), "flow.json")
	flow := `{"name":"asks","steps":[{"id":"ok","type":"approval","message":"ship {{input}}?"},
	  {"id":"after","type":"agent","agent":"echoer","input":"shipped {{input}}"}]}`
	if err := os.WriteFile(file, []byte(flow), 0o600); err != nil {
		t.Fatal(err)
	}
	must("agent", "create", "-name", "echoer", "-model", "fake:echo")
	must("workflow", "add", file)
	go cli("workflow", "run", "asks", "it")
	var step map[string]any
	var stepID int
	waitFor(t, "the step on the phone", func() bool {
		var ok bool
		step, stepID, ok = bot.sentWith("The workflow asks waits for your approval at its step ok")
		return ok
	})
	bot.push(map[string]any{"callback_query": map[string]any{"id": "q2", "data": buttonData(step, "Approve"),
		"message": map[string]any{"message_id": stepID, "chat": map[string]any{"id": 7}}}})
	waitFor(t, "the step after it to run", func() bool { return strings.Count(must("execution", "list"), "COMPLETED") == 2 })

	bot.mu.Lock()
	edits := strings.Join(bot.edits, "|")
	bot.mu.Unlock()
	if !strings.Contains(edits, "Make a note: Plan\n\nApproved from this phone.") || !strings.Contains(edits, "at its step ok\n\nApproved from this phone.") {
		t.Fatalf("edits %q", edits)
	}
	// Nothing went to the stranger.
	bot.mu.Lock()
	defer bot.mu.Unlock()
	for _, m := range bot.sent {
		if m["chat_id"].(float64) != 7 {
			t.Fatalf("sent to %v: %v", m["chat_id"], m)
		}
	}
}
