package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"aether/internal/workflow"
)

// HookHeader carries a webhook's secret.
const HookHeader = "X-Aether-Secret"

// maxHookBody is the largest body a webhook takes; it becomes the run's input.
const maxHookBody = 256 << 10

// HookSecret is a webhook's new secret. It is shown once: only its hash is kept.
type HookSecret struct {
	Secret string `json:"secret"`
	// URL is where a program on this Mac sends a POST, with the secret in Header.
	URL    string `json:"url"`
	Header string `json:"header"`
}

// HookRun names the run a webhook call started.
type HookRun struct {
	RunID string `json:"run_id"`
}

// newHookSecret makes a new secret for a webhook trigger, in place of any old
// one, and shows it once.
func (h *workflowAPI) newHookSecret(w http.ResponseWriter, r *http.Request) {
	d, err := h.store.GetWorkflow(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	t, found := webhook(d, r.PathValue("trigger"))
	if !found {
		h.fail(w, http.StatusNotFound, "not_found", "this workflow has no webhook of that name; save it with one first")
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		h.error(w, err)
		return
	}
	secret := "whs_" + base64.RawURLEncoding.EncodeToString(raw)
	if err := h.store.SetHookSecret(r.Context(), workflow.TimerKey(d.Name, t.ID), hashSecret(secret), time.Now().UTC()); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusCreated, HookSecret{Secret: secret, URL: h.hookURL(d.Name, t.ID), Header: HookHeader})
}

// hook takes a call to a webhook trigger. It needs no session or token, only
// the webhook's secret, and takes calls from programs on this Mac only.
func (h *workflowAPI) hook(w http.ResponseWriter, r *http.Request) {
	if !h.reachable(r.Host) || r.Header.Get("Origin") != "" {
		h.fail(w, http.StatusForbidden, "forbidden", "a webhook takes calls from programs on this Mac, not from web pages")
		return
	}
	ctx := r.Context()
	d, t, found, err := h.findHook(ctx, r.PathValue("workflow"), r.PathValue("trigger"))
	if err != nil {
		h.error(w, err)
		return
	}
	if !found {
		h.fail(w, http.StatusNotFound, "not_found", "no saved workflow has a webhook of that name")
		return
	}
	now := time.Now().UTC()
	hash, _, made, err := h.store.HookSecret(ctx, workflow.TimerKey(d.Name, t.ID))
	if err != nil {
		h.error(w, err)
		return
	}
	given := r.Header.Get(HookHeader)
	if !made || given == "" || subtle.ConstantTimeCompare([]byte(hashSecret(given)), []byte(hash)) != 1 {
		workflow.RefuseHook(ctx, h.store, d, t, now, "a call came without the right secret")
		h.fail(w, http.StatusUnauthorized, "unauthorized", "missing or wrong "+HookHeader)
		return
	}
	if !t.Enabled {
		workflow.RefuseHook(ctx, h.store, d, t, now, "a call came while it was switched off")
		h.fail(w, http.StatusConflict, "conflict", "this webhook is switched off")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHookBody))
	if err != nil {
		h.fail(w, http.StatusRequestEntityTooLarge, "too_large", "the body may be at most 256 KiB")
		return
	}
	if !utf8.Valid(body) {
		h.fail(w, http.StatusBadRequest, "invalid_request", "the body must be text")
		return
	}
	run, err := workflow.StartFromHook(ctx, h.store, d, t, string(body), now)
	if errors.Is(err, workflow.ErrBusy) {
		w.Header().Set("Retry-After", "10")
		h.fail(w, http.StatusTooManyRequests, "busy", "the workflow is busy ("+strings.TrimPrefix(err.Error(), workflow.ErrBusy.Error()+": ")+"); try again later")
		return
	}
	if err != nil {
		h.error(w, err)
		return
	}
	h.runner.Wake()
	h.respond(w, http.StatusAccepted, HookRun{RunID: run.ID})
}

// findHook finds a saved workflow by name, and its webhook trigger.
func (h *workflowAPI) findHook(ctx context.Context, name, trigger string) (workflow.Definition, workflow.Trigger, bool, error) {
	all, err := h.store.ListWorkflows(ctx)
	if err != nil {
		return workflow.Definition{}, workflow.Trigger{}, false, err
	}
	for _, d := range all {
		if d.Name == name {
			t, found := webhook(d, trigger)
			return d, t, found, nil
		}
	}
	return workflow.Definition{}, workflow.Trigger{}, false, nil
}

func webhook(d workflow.Definition, id string) (workflow.Trigger, bool) {
	for _, t := range d.Triggers {
		if t.ID == id && t.Type == workflow.TriggerWebhook {
			return t, true
		}
	}
	return workflow.Trigger{}, false
}

func (h *workflowAPI) hookURL(name, trigger string) string {
	prefix := "http://" + h.address + "/v1/hooks/"
	if h.publicURL != "" {
		prefix = h.publicURL + "/v1/hooks/"
	}
	if h.account != "" {
		prefix += url.PathEscape(h.account) + "/"
	}
	return prefix + url.PathEscape(name) + "/" + url.PathEscape(trigger)
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
