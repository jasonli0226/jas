package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

const okStream = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"

type rejectCall struct {
	kind                  RejectKind
	model, effort, reason string
}

// effortServer rejects any request that carries a reasoning effort with
// body, and streams a reply otherwise. It records whether each request had one.
func effortServer(t *testing.T, body string) (*httptest.Server, *[]bool) {
	t.Helper()
	var mu sync.Mutex
	var had []bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		assert.NoErr(t, json.NewDecoder(r.Body).Decode(&req))
		_, effort := req["reasoning_effort"]
		mu.Lock()
		had = append(had, effort)
		mu.Unlock()
		if effort {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(body))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(okStream))
	}))
	t.Cleanup(srv.Close)
	return srv, &had
}

func streamEffort(t *testing.T, o *OpenAI, effort string) error {
	t.Helper()
	out, errc := o.Stream(context.Background(), Request{Model: "m", ReasoningEffort: effort, Messages: []Message{
		{Role: RoleUser, Content: []ContentBlock{{Type: BlockText, Text: "hi"}}},
	}})
	_, err := drainEvents(out, errc)
	return err
}

func TestOpenAI_EffortRejectedRetriesWithout(t *testing.T) {
	srv, had := effortServer(t, `{"error":{"message":"reasoning.effort: Invalid option: expected one of \"low\"|\"high\"","code":400}}`)
	o := newOpenAI(srv.URL)
	var calls []rejectCall
	o.OnReject = func(kind RejectKind, model, effort, reason string) {
		calls = append(calls, rejectCall{kind, model, effort, reason})
	}
	assert.NoErr(t, streamEffort(t, o, "off"))
	// The second request of the session skips the effort: no repeat 400.
	assert.NoErr(t, streamEffort(t, o, "off"))
	if got := *had; len(got) != 3 || !got[0] || got[1] || got[2] {
		t.Fatalf("requests carried effort = %v, want [true false false]", got)
	}
	if len(calls) != 1 {
		t.Fatalf("OnReject calls = %+v, want one", calls)
	}
	c := calls[0]
	assert.Eq(t, c.kind, RejectEffort)
	assert.Eq(t, c.model, "m")
	assert.Eq(t, c.effort, "off")
	assert.Eq(t, c.reason, `reasoning.effort: Invalid option: expected one of "low"|"high"`)
}

func TestOpenAI_MandatoryReasoningRetriesWithout(t *testing.T) {
	srv, had := effortServer(t, `{"error":{"message":"Reasoning is mandatory for this endpoint and cannot be disabled.","code":400}}`)
	o := newOpenAI(srv.URL)
	assert.NoErr(t, streamEffort(t, o, "off"))
	assert.Eq(t, len(*had), 2)
}

func TestOpenAI_SkipEffortBeforeFirstRequest(t *testing.T) {
	srv, had := effortServer(t, `{"error":{"message":"reasoning.effort: Invalid option"}}`)
	o := newOpenAI(srv.URL)
	o.SkipEffort("m", "low")
	assert.NoErr(t, streamEffort(t, o, "low"))
	if got := *had; len(got) != 1 || got[0] {
		t.Fatalf("requests carried effort = %v, want [false]", got)
	}
	// Another value is still sent: the refusal was of "low" only.
	assert.NoErr(t, streamEffort(t, o, "high"))
	if got := *had; len(got) != 3 || !got[1] {
		t.Fatalf("requests carried effort = %v, want high sent first", got)
	}
}

func TestEffortRejected_OnlyWhenTheEffortIsNamed(t *testing.T) {
	for body, want := range map[string]bool{
		`reasoning.effort: Invalid option: expected one of "low"`:          true,
		`Unsupported parameter: reasoning_effort`:                          true,
		`Reasoning is mandatory for this endpoint and cannot be disabled.`: true,
		`max_tokens must exceed the reasoning token budget`:                false,
		`reasoning output exceeded the provider limit`:                     false,
	} {
		assert.Eq(t, effortRejected(&HTTPError{Status: http.StatusBadRequest, Body: body}), want)
	}
}

func TestOpenAI_Other400KeepsEffortAndFails(t *testing.T) {
	srv, had := effortServer(t, `{"error":{"message":"messages: too many"}}`)
	o := newOpenAI(srv.URL)
	o.OnReject = func(RejectKind, string, string, string) { t.Fatal("OnReject called for an unrelated 400") }
	var herr *HTTPError
	if err := streamEffort(t, o, "low"); !errors.As(err, &herr) || herr.Status != http.StatusBadRequest {
		t.Fatalf("err = %v, want the HTTP 400", err)
	}
	assert.Eq(t, len(*had), 1)
}

func TestOpenAI_ModelRejectedReported(t *testing.T) {
	for _, body := range []string{
		`{"error":{"message":"deepseek/deepseek-v4 is not a valid model ID","code":400}}`,
		`{"error":{"message":"The model ` + "`x`" + ` does not exist","code":"model_not_found"}}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(body))
		}))
		o := newOpenAI(srv.URL)
		var calls []rejectCall
		o.OnReject = func(kind RejectKind, model, effort, reason string) {
			calls = append(calls, rejectCall{kind, model, effort, reason})
		}
		_, err := streamAll(t, o)
		srv.Close()
		if err == nil {
			t.Fatal("want an error")
		}
		if len(calls) != 1 || calls[0].kind != RejectModel || calls[0].model != "m" {
			t.Fatalf("body %s: OnReject calls = %+v, want one model reject", body, calls)
		}
	}
}

func TestRejectReason_FallsBackToBody(t *testing.T) {
	assert.Eq(t, rejectReason(" plain text\n"), "plain text")
	long := strings.Repeat("x", 600)
	if got := rejectReason(long); len(got) > maxReasonLen+len("…") {
		t.Fatalf("reason not truncated: %d bytes", len(got))
	}
}

func TestOpenAI_Models(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Eq(t, r.URL.Path, "/models")
		auth = r.Header.Get("Authorization")
		w.Write([]byte(`{"data":[{"id":"a/b"},{"id":"c/d"},{"id":""}]}`))
	}))
	defer srv.Close()
	ids, err := newOpenAI(srv.URL + "/").Models(context.Background())
	assert.NoErr(t, err)
	assert.Eq(t, strings.Join(ids, ","), "a/b,c/d")
	assert.Eq(t, auth, "Bearer "+testKey)
}

func TestOpenAI_ModelsHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte("no " + testKey))
	}))
	defer srv.Close()
	_, err := newOpenAI(srv.URL).Models(context.Background())
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Fatalf("err = %v, want a redacted error", err)
	}
}
