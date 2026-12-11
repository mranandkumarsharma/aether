package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"aether/internal/execution"
)

const (
	streamPoll      = 200 * time.Millisecond
	streamHeartbeat = 15 * time.Second
	streamWrite     = 10 * time.Second
	maxStreams      = 20
)

// streamEvents sends events as Server-Sent Events until the execution stops
// advancing. It reads the journal, so a client can resume with Last-Event-ID
// after any interruption, including a daemon restart.
func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request, id string, after int64) {
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			s.fail(w, http.StatusBadRequest, "invalid_request", "Last-Event-ID must be a non-negative integer")
			return
		}
		after = n
	}
	defer s.streams.Add(-1)
	if s.streams.Add(1) > maxStreams {
		s.fail(w, http.StatusTooManyRequests, "too_many_streams", "too many open event streams")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	// send writes and flushes one frame within a deadline, so that a client
	// that stops reading cannot hold the stream open.
	send := func(frame string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(streamWrite)) // Not all writers support it.
		if _, err := w.Write([]byte(frame)); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	poll := time.NewTicker(streamPoll)
	defer poll.Stop()
	lastWrite := time.Now()
	for {
		// State is read first: if it is final, the events that follow are all
		// there will be.
		x, err := s.Store.GetExecution(r.Context(), id)
		if err != nil {
			return
		}
		events, err := s.Store.ListEvents(r.Context(), id, after, maxEventsPage)
		if err != nil {
			return
		}
		for _, e := range events {
			data, err := json.Marshal(toEvent(e))
			if err != nil || !send(fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", e.Sequence, e.Type, data)) {
				return
			}
			after, lastWrite = e.Sequence, time.Now()
		}
		if len(events) == maxEventsPage {
			continue
		}
		if x.State.Terminal() || x.State == execution.StateRecoveryRequired {
			send(fmt.Sprintf("event: end\ndata: {\"state\":%q}\n\n", x.State))
			return
		}
		if time.Since(lastWrite) >= streamHeartbeat {
			if !send(": waiting\n\n") {
				return
			}
			lastWrite = time.Now()
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.Stop:
			return
		case <-poll.C:
		}
	}
}
