package api

import (
	"context"
	"net/http"
	"time"
)

// Phone is the owner's Telegram bot, as the API controls it.
type Phone interface {
	// Pair makes a code; the chat that sends it to the bot is paired.
	Pair() (code string, until time.Time, err error)
	Unpair(ctx context.Context) error
	Paired(ctx context.Context) (bool, error)
	BotName(ctx context.Context) (string, error)
}

// TelegramStatus is GET /v1/telegram.
type TelegramStatus struct {
	// Ready says the daemon has a bot token; Paired, that a chat is paired.
	Ready  bool   `json:"ready"`
	Paired bool   `json:"paired"`
	Bot    string `json:"bot,omitempty"`
	Hint   string `json:"hint,omitempty"`
}

// TelegramPairing is POST /v1/telegram/pair.
type TelegramPairing struct {
	Code    string    `json:"code"`
	Until   time.Time `json:"until"`
	Bot     string    `json:"bot,omitempty"`
	Message string    `json:"message"`
}

const noBot = `no bot token: make a bot with @BotFather in Telegram, then: security add-generic-password -a "$USER" -s aether-telegram -w, and restart the daemon`

type phoneAPI struct {
	replier
	phone Phone
}

func (h *phoneAPI) routes() []route {
	return []route{
		{"GET /v1/telegram", h.status, false},
		{"POST /v1/telegram/pair", h.pair, false},
		{"DELETE /v1/telegram", h.unpair, false},
	}
}

func (h *phoneAPI) status(w http.ResponseWriter, r *http.Request) {
	if h.phone == nil {
		h.respond(w, http.StatusOK, TelegramStatus{Hint: noBot})
		return
	}
	paired, err := h.phone.Paired(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	out := TelegramStatus{Ready: true, Paired: paired}
	out.Bot, _ = h.phone.BotName(r.Context())
	h.respond(w, http.StatusOK, out)
}

func (h *phoneAPI) pair(w http.ResponseWriter, r *http.Request) {
	if h.phone == nil {
		h.fail(w, http.StatusConflict, "conflict", noBot)
		return
	}
	code, until, err := h.phone.Pair()
	if err != nil {
		h.error(w, err)
		return
	}
	bot, _ := h.phone.BotName(r.Context())
	to := "your bot"
	if bot != "" {
		to = "@" + bot
	}
	h.respond(w, http.StatusOK, TelegramPairing{Code: code, Until: until, Bot: bot,
		Message: "In Telegram, send " + to + " this within 10 minutes: /start " + code})
}

func (h *phoneAPI) unpair(w http.ResponseWriter, r *http.Request) {
	if h.phone == nil {
		h.fail(w, http.StatusConflict, "conflict", noBot)
		return
	}
	if err := h.phone.Unpair(r.Context()); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, map[string]string{"status": "unpaired"})
}
