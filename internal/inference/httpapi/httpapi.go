// Package httpapi is the HTTP behaviour shared by model provider adapters:
// bounded responses, no redirects, safe retries, and keys kept out of errors.
// It depends only on the standard library.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxResponseBytes = 4 << 20
	// MaxAttempts bounds how often one request is sent.
	MaxAttempts  = 6
	maxRetryWait = time.Minute
	defaultWait  = 10 * time.Second
	// A dropped connection or a server fault is usually brief. The wait grows
	// with each of these retries.
	maxFaultRetries = 2
	faultWait       = time.Second
)

// errConnection marks a request that got no complete answer.
var errConnection = errors.New("connection failed")

type Client struct {
	// Provider names the provider in errors.
	Provider string
	BaseURL  string
	// Wait pauses between attempts; tests replace it.
	Wait func(context.Context, time.Duration) error
	// RetryOnce lists provider error codes worth one immediate retry.
	RetryOnce []string
	http      *http.Client
}

func New(provider, baseURL string) *Client {
	return &Client{
		Provider: provider,
		BaseURL:  baseURL,
		Wait:     sleep,
		http: &http.Client{
			Timeout: 2 * time.Minute,
			// A redirect could carry the key or the request elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// SetTimeout bounds each request, such as longer for a model on this Mac,
// which answers more slowly than a cloud one.
func (c *Client) SetTimeout(d time.Duration) { c.http.Timeout = d }

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type apiError struct {
	Error struct {
		Message string `json:"message"`
		Code    any    `json:"code"`
		Details []struct {
			RetryDelay string `json:"retryDelay"`
		} `json:"details"`
	} `json:"error"`
}

// Post sends a model request and returns the body of a 200 response. header
// carries the key, which is removed from any error text.
func (c *Client) Post(ctx context.Context, path string, header http.Header, key string, body []byte) ([]byte, error) {
	var data []byte
	err := c.do(ctx, path, header, key, body, func(r io.Reader) error {
		var err error
		data, err = io.ReadAll(r)
		return err
	})
	return data, err
}

// do sends a request, and gives the body of a 200 response to read.
//
// Rate-limited, overloaded, and briefly failing requests are retried, which is
// safe because a model request has no side effects. The provider may charge for
// an attempt whose answer was lost.
func (c *Client) do(ctx context.Context, path string, header http.Header, key string, body []byte, read func(io.Reader) error) error {
	retried, faults := false, 0
	// retryFault waits before another try after a fault, if any are left.
	retryFault := func(cause error) error {
		if faults >= maxFaultRetries || ctx.Err() != nil {
			return cause
		}
		faults++
		// Three times as long on the second retry.
		if err := c.Wait(ctx, faultWait*time.Duration(2*faults-1)); err != nil {
			return fmt.Errorf("%s: waiting to retry: %w", c.Provider, err)
		}
		return nil
	}
	redact := func(s string) string {
		// Replacing nothing, for a server with no key, would put the word
		// between every two letters.
		if key == "" {
			return s
		}
		return strings.ReplaceAll(s, key, "[redacted]")
	}
	for attempt := 1; ; attempt++ {
		status, resHeader, data, err := c.send(ctx, path, header, body, read)
		if err != nil {
			var reported *StreamError
			if errors.As(err, &reported) {
				if !retried && slices.Contains(c.RetryOnce, reported.Code) {
					retried = true
					continue
				}
				return fmt.Errorf("%s: %s", c.Provider, redact(reported.Message))
			}
			failure := fmt.Errorf("%s: %w", c.Provider, err)
			if !errors.Is(err, errConnection) {
				return failure
			}
			if err := retryFault(failure); err != nil {
				return err
			}
			continue
		}
		if status == http.StatusOK {
			return nil
		}

		var parsed apiError
		_ = json.Unmarshal(data, &parsed) // A non-JSON body leaves it empty.
		failure := fmt.Errorf("%s: HTTP %d: %s", c.Provider, status, redact(parsed.Error.Message))
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			// The variable wins over the Keychain, which is easy to forget.
			return fmt.Errorf("%w (check the %s API key; %s_API_KEY, if set, overrides the Keychain)",
				failure, c.Provider, strings.ToUpper(c.Provider))
		}
		if attempt >= MaxAttempts {
			return failure
		}
		code, _ := parsed.Error.Code.(string)
		switch {
		case status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable:
			delay := retryDelay(resHeader, parsed)
			if delay > maxRetryWait {
				return fmt.Errorf("%s: rate limit reached; try again in %s", c.Provider, delay.Round(time.Second))
			}
			if err := c.Wait(ctx, delay); err != nil {
				return fmt.Errorf("%s: waiting to retry: %w", c.Provider, err)
			}
		case status == http.StatusInternalServerError || status == http.StatusBadGateway ||
			status == http.StatusGatewayTimeout:
			if err := retryFault(failure); err != nil {
				return err
			}
		case !retried && slices.Contains(c.RetryOnce, code):
			retried = true
		default:
			return failure
		}
	}
}

// retryDelay reads the Retry-After header, or a retryDelay in the body.
func retryDelay(h http.Header, e apiError) time.Duration {
	if seconds, err := strconv.ParseFloat(h.Get("Retry-After"), 64); err == nil && seconds >= 0 {
		return max(time.Duration(seconds*float64(time.Second)), time.Second)
	}
	for _, d := range e.Error.Details {
		if delay, err := time.ParseDuration(d.RetryDelay); err == nil && delay >= 0 {
			return max(delay, time.Second)
		}
	}
	return defaultWait
}

// send makes one attempt. A 200 body goes to read; any other is returned.
func (c *Client) send(ctx context.Context, path string, header http.Header, body []byte,
	read func(io.Reader) error) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("build request: %w", err)
	}
	req.Header = header.Clone()
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("send request: %w: %w", errConnection, err)
	}
	defer res.Body.Close()
	bounded := &boundedReader{r: res.Body, left: maxResponseBytes}
	if res.StatusCode == http.StatusOK {
		return res.StatusCode, res.Header, nil, bounded.explain(read(bounded))
	}
	data, err := io.ReadAll(bounded)
	return res.StatusCode, res.Header, data, bounded.explain(err)
}

var errTooLarge = errors.New("response is too large")

// boundedReader stops at the size limit, and remembers why reading failed.
type boundedReader struct {
	r      io.Reader
	left   int
	failed error
}

func (b *boundedReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if b.left -= n; b.left < 0 {
		b.failed = errTooLarge
		return 0, b.failed
	}
	if err != nil && err != io.EOF {
		b.failed = fmt.Errorf("read response: %w: %w", errConnection, err)
	}
	return n, err
}

// explain prefers what went wrong on the connection to what a parser made of it.
func (b *boundedReader) explain(err error) error {
	if b.failed != nil {
		return b.failed
	}
	return err
}
