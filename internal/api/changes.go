package api

import (
	"context"
	"net/http"
	"time"
)

// changeWait is how long a request for changes waits before answering that
// there are none. It stays below the server's write timeout.
const changeWait = 20 * time.Second

// Changes names the state of Aether's data. A page asks again with it, and is
// answered when something has changed, rather than asking for everything
// every few seconds.
type Changes struct {
	Version string `json:"version"`
}

type changeStore interface {
	ChangeVersion() string
	WaitForChange(ctx context.Context, since string) string
}

type changeAPI struct {
	replier
	store changeStore
	stop  <-chan struct{}
}

func (h *changeAPI) routes() []route {
	return []route{{"GET /v1/changes", h.changes, true}}
}

// changes answers at once if the version differs from since (or since is
// empty), and otherwise at the next change, after changeWait, or when the
// daemon stops.
func (h *changeAPI) changes(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), changeWait)
	defer cancel()
	go func() {
		select {
		case <-h.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	h.respond(w, http.StatusOK, Changes{Version: h.store.WaitForChange(ctx, r.URL.Query().Get("since"))})
}
