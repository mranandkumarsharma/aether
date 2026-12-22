// Package telegram brings what waits for the owner to their phone, through a
// Telegram bot they made: each approval as a short line with Approve and Deny
// buttons. It knows nothing of the engine: the daemon gives
// it what is waiting and a way to answer it, the same way the page answers.
//
// Bot chats pass through Telegram's servers, so a message is a short line
// (the tool and its target), never a mail's body or a file's contents. Only
// the one chat paired with a code shown on this Mac is listened to.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Client calls the Bot API. Base is https://api.telegram.org, or a stand-in
// in tests; the token is read when needed and never written anywhere.
type Client struct {
	Base  string
	Token func(ctx context.Context) (string, error)
	HTTP  *http.Client
}

// Update is one thing that happened in a chat with the bot: a message, or a
// tap on one of its buttons.
type Update struct {
	ID       int64
	ChatID   int64
	Text     string
	Callback string // the tap's ID, to answer it
	Data     string // what the tapped button carries
	Message  int64  // the message the button was on
}

const maxText = 4000 // Telegram takes 4096 characters.

// Button is a label and what a tap sends back (at most 64 bytes).
type Button struct{ Label, Data string }

func (c *Client) call(ctx context.Context, method string, body any, out any) error {
	token, err := c.Token(ctx)
	if err != nil {
		return err
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/bot"+token+"/"+method, bytes.NewReader(data))
	if err != nil {
		return errors.New("telegram: could not make the request")
	}
	req.Header.Set("Content-Type", "application/json")
	h := c.HTTP
	if h == nil {
		h = &http.Client{Timeout: 70 * time.Second}
	}
	resp, err := h.Do(req)
	if err != nil {
		// The address holds the token: only the reason is kept.
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return fmt.Errorf("telegram %s: %w", method, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("telegram %s: %w", method, err)
	}
	var reply struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return fmt.Errorf("telegram %s: status %d", method, resp.StatusCode)
	}
	if !reply.OK {
		return fmt.Errorf("telegram %s: %s", method, clip(reply.Description, 200))
	}
	if out != nil {
		return json.Unmarshal(reply.Result, out)
	}
	return nil
}

// Updates waits up to wait for what happened after offset.
func (c *Client) Updates(ctx context.Context, offset int64, wait time.Duration) ([]Update, error) {
	var raw []struct {
		UpdateID int64 `json:"update_id"`
		Message  *struct {
			Text string `json:"text"`
			Chat struct {
				ID int64 `json:"id"`
			} `json:"chat"`
		} `json:"message"`
		CallbackQuery *struct {
			ID      string `json:"id"`
			Data    string `json:"data"`
			Message *struct {
				MessageID int64 `json:"message_id"`
				Chat      struct {
					ID int64 `json:"id"`
				} `json:"chat"`
			} `json:"message"`
		} `json:"callback_query"`
	}
	body := map[string]any{"offset": offset, "timeout": int(wait.Seconds()), "allowed_updates": []string{"message", "callback_query"}}
	if err := c.call(ctx, "getUpdates", body, &raw); err != nil {
		return nil, err
	}
	out := make([]Update, 0, len(raw))
	for _, r := range raw {
		u := Update{ID: r.UpdateID}
		switch {
		case r.Message != nil:
			u.ChatID, u.Text = r.Message.Chat.ID, r.Message.Text
		case r.CallbackQuery != nil && r.CallbackQuery.Message != nil:
			q := r.CallbackQuery
			u.ChatID, u.Callback, u.Data, u.Message = q.Message.Chat.ID, q.ID, q.Data, q.Message.MessageID
		}
		out = append(out, u)
	}
	return out, nil
}

// Send writes plain text to a chat, with buttons in one row if any, and gives
// the message's ID.
func (c *Client) Send(ctx context.Context, chat int64, text string, buttons ...Button) (int64, error) {
	body := map[string]any{"chat_id": chat, "text": clip(text, maxText), "link_preview_options": map[string]bool{"is_disabled": true}}
	if len(buttons) > 0 {
		row := make([]map[string]string, len(buttons))
		for i, b := range buttons {
			row[i] = map[string]string{"text": b.Label, "callback_data": b.Data}
		}
		body["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]string{row}}
	}
	var sent struct {
		MessageID int64 `json:"message_id"`
	}
	if err := c.call(ctx, "sendMessage", body, &sent); err != nil {
		return 0, err
	}
	return sent.MessageID, nil
}

// Edit replaces a message's text, and takes its buttons away.
func (c *Client) Edit(ctx context.Context, chat, message int64, text string) error {
	return c.call(ctx, "editMessageText", map[string]any{"chat_id": chat, "message_id": message, "text": clip(text, maxText)}, nil)
}

// Answer ends the spinner on a tapped button, with a short note.
func (c *Client) Answer(ctx context.Context, callback, text string) error {
	return c.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": callback, "text": clip(text, 190)}, nil)
}

// Name is the bot's username, to tell the owner whom to write to.
func (c *Client) Name(ctx context.Context) (string, error) {
	var me struct {
		Username string `json:"username"`
	}
	if err := c.call(ctx, "getMe", map[string]any{}, &me); err != nil {
		return "", err
	}
	return me.Username, nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
