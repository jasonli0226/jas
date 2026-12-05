package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// RejectKind names what an endpoint refused with HTTP 400.
type RejectKind string

const (
	// RejectModel: the endpoint does not know the model id.
	RejectModel RejectKind = "model"
	// RejectEffort: the model refuses the reasoning effort value.
	RejectEffort RejectKind = "effort"
)

// maxReasonLen caps the reason kept from a rejection body.
const maxReasonLen = 300

// maxModelsBytes caps a /models response (OpenRouter's is a few MB).
const maxModelsBytes = 64 << 20

// modelRejected reports whether a 400 refuses the model id itself.
func modelRejected(e *HTTPError) bool {
	if e.Status != http.StatusBadRequest { // a 404 may be a proxy page, not the endpoint
		return false
	}
	b := strings.ToLower(e.Body)
	return strings.Contains(b, "not a valid model id") || strings.Contains(b, "model_not_found") ||
		(strings.Contains(b, "model") && strings.Contains(b, "does not exist"))
}

// effortRejected reports whether a 400 to a request carrying a reasoning
// effort refuses it: a message naming the effort field ("reasoning.effort:
// Invalid option", "reasoning_effort"), or "off" on a model that always
// thinks ("Reasoning is mandatory … cannot be disabled"). Other 400s that
// mention reasoning are not the effort's fault.
func effortRejected(e *HTTPError) bool {
	if e.Status != http.StatusBadRequest {
		return false
	}
	b := strings.ToLower(e.Body)
	return strings.Contains(b, "reasoning.effort") || strings.Contains(b, "reasoning_effort") ||
		(strings.Contains(b, "reasoning") && (strings.Contains(b, "mandatory") || strings.Contains(b, "cannot be disabled")))
}

// rejectReason is the provider's own message from an error body: the JSON
// error.message when there is one, else the trimmed body, capped.
func rejectReason(body string) string {
	var v struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := strings.TrimSpace(body)
	if json.Unmarshal([]byte(body), &v) == nil && v.Error.Message != "" {
		msg = strings.TrimSpace(v.Error.Message)
	}
	if len(msg) > maxReasonLen {
		msg = msg[:maxReasonLen] + "…"
	}
	return msg
}

// SkipEffort sends model's requests that ask for effort without one, as
// after the endpoint refused that value. Other values are still sent.
func (o *OpenAI) SkipEffort(model, effort string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.noEffort == nil {
		o.noEffort = map[[2]string]bool{}
	}
	o.noEffort[[2]string{model, effort}] = true
}

func (o *OpenAI) effortSkipped(model, effort string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.noEffort[[2]string{model, effort}]
}

func (o *OpenAI) reject(kind RejectKind, req Request, e *HTTPError) {
	if o.OnReject != nil {
		o.OnReject(kind, req.Model, req.ReasoningEffort, rejectReason(e.Body))
	}
}

// Models lists the model ids the endpoint serves (GET <base>/models).
func (o *OpenAI) Models(ctx context.Context) ([]string, error) {
	url := strings.TrimRight(o.BaseURL, "/") + "/models"
	hr, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if o.APIKey != "" {
		hr.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	client := o.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(hr)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, readHTTPError(resp, o.APIKey)
	}
	defer resp.Body.Close()
	var l struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxModelsBytes)).Decode(&l); err != nil {
		return nil, fmt.Errorf("decode model list: %w", err)
	}
	ids := make([]string, 0, len(l.Data))
	for _, m := range l.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}
