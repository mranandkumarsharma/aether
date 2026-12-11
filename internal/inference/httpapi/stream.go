package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
)

// maxEventBytes bounds one server-sent event.
const maxEventBytes = 1 << 20

// StreamError is a failure the provider reported partway through a stream.
type StreamError struct{ Code, Message string }

func (e *StreamError) Error() string { return e.Message }

// ErrCutOff means a stream ended before the answer did. The request is retried.
var ErrCutOff = fmt.Errorf("%w: the answer was cut off", errConnection)

// Stream is Post for an answer that arrives as server-sent events. read gets
// the data of each, and finish reports whether the answer is complete.
//
// A retry starts the answer again, so read must be reset by start.
func (c *Client) Stream(ctx context.Context, path string, header http.Header, key string, body []byte,
	start func(), read func(data []byte) error, finish func() error) error {
	return c.do(ctx, path, header, key, body, func(r io.Reader) error {
		start()
		lines := bufio.NewScanner(r)
		lines.Buffer(nil, maxEventBytes)
		for lines.Scan() {
			// Event names are repeated in the data, so only data lines matter.
			data, ok := bytes.CutPrefix(lines.Bytes(), []byte("data:"))
			if data = bytes.TrimSpace(data); !ok || len(data) == 0 {
				continue
			}
			if string(data) == "[DONE]" {
				break
			}
			if err := read(data); err != nil {
				return err
			}
		}
		if err := lines.Err(); err != nil {
			return fmt.Errorf("read stream: %w", err)
		}
		return finish()
	})
}
