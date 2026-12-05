package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrContextLength is returned when the provider rejects the request because
// the prompt exceeds the model's context window.
var ErrContextLength = errors.New("context_length_exceeded")

// ErrStreamTruncated is returned when the stream ends without a finish_reason,
// e.g. because the connection dropped mid-answer.
var ErrStreamTruncated = errors.New("stream ended without finish_reason")

// HTTPError is a non-2xx response. It never includes request headers (and so
// never the API key).
type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("provider returned HTTP %d: %s", e.Status, e.Body)
}

const (
	defaultRetries   = 3
	maxErrBodyBytes  = 4096
	baseRetryBackoff = time.Second
	maxRetryWait     = 60 * time.Second
)

// OpenAI talks to any OpenAI-compatible /chat/completions endpoint.
type OpenAI struct {
	BaseURL, APIKey string
	HTTP            *http.Client
	IdleTimeout     time.Duration
	Retries         int // retries after the first attempt; 0 means the default (3)
	// Sleep waits d or returns ctx.Err() if ctx ends first; nil uses a timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

var _ Provider = (*OpenAI)(nil)

// Stream implements Provider.
func (o *OpenAI) Stream(ctx context.Context, req Request) (<-chan StreamEvent, <-chan error) {
	out := make(chan StreamEvent)
	errc := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errc)
		if err := o.run(ctx, req, out); err != nil {
			errc <- err
		}
	}()
	return out, errc
}

func (o *OpenAI) run(ctx context.Context, req Request, out chan<- StreamEvent) error {
	// Cancelling on every return path releases the ReadSSE goroutines.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	body, err := json.Marshal(encodeRequest(req, strings.Contains(o.BaseURL, "openrouter.ai")))
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	resp, err := o.doWithRetry(ctx, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	payloads, sseErr := ReadSSE(ctx, resp.Body, o.IdleTimeout)
	finished := false
	for p := range payloads {
		evs, err := parseChunk(p)
		if err != nil {
			return err
		}
		for _, ev := range evs {
			if ev.FinishReason != "" {
				finished = true
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	if err := <-sseErr; err != nil {
		return err
	}
	if !finished {
		return ErrStreamTruncated
	}
	return nil
}

func (o *OpenAI) doWithRetry(ctx context.Context, body []byte) (*http.Response, error) {
	retries := o.Retries
	if retries <= 0 {
		retries = defaultRetries
	}
	client := o.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	sleep := o.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	backoff := baseRetryBackoff
	for attempt := 0; ; attempt++ {
		resp, err := o.send(ctx, client, body)
		wait := backoff
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Transport errors before any body byte are retryable.
		case resp.StatusCode/100 == 2:
			return resp, nil
		default:
			herr := readHTTPError(resp, o.APIKey)
			if herr.Status == http.StatusBadRequest && strings.Contains(herr.Body, "context_length_exceeded") {
				return nil, fmt.Errorf("%w: %s", ErrContextLength, herr.Body)
			}
			if !retryableStatus(herr.Status) {
				return nil, herr
			}
			err = herr
			if ra := parseRetryAfter(resp.Header.Get("Retry-After")); ra > 0 {
				wait = ra
			}
		}
		if attempt >= retries {
			return nil, err
		}
		if wait > maxRetryWait {
			wait = maxRetryWait
		}
		if err := sleep(ctx, wait); err != nil {
			return nil, err
		}
		backoff *= 2
	}
}

func (o *OpenAI) send(ctx context.Context, client *http.Client, body []byte) (*http.Response, error) {
	url := strings.TrimRight(o.BaseURL, "/") + "/chat/completions"
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Accept", "text/event-stream")
	if o.APIKey != "" {
		hr.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	return client.Do(hr)
}

func readHTTPError(resp *http.Response, apiKey string) *HTTPError {
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrBodyBytes))
	body := string(b)
	if apiKey != "" {
		body = strings.ReplaceAll(body, apiKey, "[REDACTED]")
	}
	return &HTTPError{Status: resp.StatusCode, Body: body}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func retryableStatus(s int) bool {
	return s == http.StatusRequestTimeout || s == http.StatusTooManyRequests || s >= 500
}

func parseRetryAfter(v string) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// --- request encoding ---
