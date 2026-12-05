package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/settings"
)

func rejectEnv(t *testing.T, model, baseURL, effort string) *env {
	t.Helper()
	return &env{home: t.TempDir(), red: &core.Redactor{},
		cfg: settings.Run{Model: model, BaseURL: baseURL, ReasoningEffort: effort}}
}

func TestRejects_ExpireAfterTTL(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	assert.NoErr(t, recordReject(home, providers.RejectModel, "http://x/", "old", "", "gone", now.Add(-rejectTTL-time.Hour)))
	assert.NoErr(t, recordReject(home, providers.RejectModel, "http://x", "new", "", "bad id", now))
	s := loadRejects(home, now)
	if _, ok := s.Models[rejectKey("http://x", "old")]; ok {
		t.Fatal("expired entry kept")
	}
	assert.Eq(t, s.Models[rejectKey("http://x", "new")].Reason, "bad id")
}

func TestCheckModel_RememberedModelRefusalIsUsageError(t *testing.T) {
	e := rejectEnv(t, "deepseek/deepseek-v4", "http://local", "")
	assert.NoErr(t, recordReject(e.home, providers.RejectModel, "http://local", "deepseek/deepseek-v4", "", "deepseek/deepseek-v4 is not a valid model ID", time.Now()))
	err := e.checkModel(context.Background(), &providers.OpenAI{BaseURL: "http://local"})
	var ee *core.ExitError
	if !errors.As(err, &ee) || ee.Code != core.ExitUsage {
		t.Fatalf("err = %v, want exit 2", err)
	}
	assert.Contains(t, ee.Reason, "is not a valid model ID")
	// Another endpoint may serve the id.
	e.cfg.BaseURL = "http://other"
	assert.NoErr(t, e.checkModel(context.Background(), &providers.OpenAI{BaseURL: "http://other"}))
}

func TestCheckModel_RememberedEffortRefusalSkipsEffort(t *testing.T) {
	var withEffort atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 4096)
		n, _ := r.Body.Read(b)
		if strings.Contains(string(b[:n]), "reasoning_effort") {
			withEffort.Add(1)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()
	e := rejectEnv(t, "m", srv.URL, "off")
	assert.NoErr(t, recordReject(e.home, providers.RejectEffort, srv.URL, "m", "off", "Reasoning is mandatory", time.Now()))
	p := newProvider(e.home, srv.URL, "", providers.CacheAuto, e.red.Redact, nil)
	assert.NoErr(t, e.checkModel(context.Background(), p))
	assert.Eq(t, newProvider(e.home, srv.URL, "", providers.CacheOff, e.red.Redact, nil).PromptCache, providers.CacheOff)
	out, errc := p.Stream(context.Background(), providers.Request{Model: "m", ReasoningEffort: "off"})
	for range out {
	}
	assert.NoErr(t, <-errc)
	assert.Eq(t, withEffort.Load(), int32(0))
}

// The chat builds its providers with newProvider too, so a remembered
// effort refusal costs it no 400 either.
func TestNewProvider_SeedsRememberedEffortRefusals(t *testing.T) {
	var withEffort atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 4096)
		n, _ := r.Body.Read(b)
		if strings.Contains(string(b[:n]), "reasoning_effort") {
			withEffort.Add(1)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()
	home := t.TempDir()
	assert.NoErr(t, recordReject(home, providers.RejectEffort, srv.URL, "a/b", "off", "mandatory", time.Now()))
	assert.NoErr(t, recordReject(home, providers.RejectEffort, "http://elsewhere", "a/b", "low", "no", time.Now()))
	p := newProvider(home, srv.URL, "", providers.CacheAuto, func(s string) string { return s }, nil)
	for _, effort := range []string{"off", "low"} {
		out, errc := p.Stream(context.Background(), providers.Request{Model: "a/b", ReasoningEffort: effort})
		for range out {
		}
		assert.NoErr(t, <-errc)
	}
	assert.Eq(t, withEffort.Load(), int32(1)) // only "low": refused elsewhere, not here
}

func TestNewProvider_RecordsRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"x/y is not a valid model ID"}}`))
	}))
	defer srv.Close()
	home := t.TempDir()
	p := newProvider(home, srv.URL, "", providers.CacheAuto, func(s string) string { return s }, nil)
	out, errc := p.Stream(context.Background(), providers.Request{Model: "x/y"})
	for range out {
	}
	if <-errc == nil {
		t.Fatal("want the 400")
	}
	assert.Eq(t, loadRejects(home, time.Now()).Models[rejectKey(srv.URL, "x/y")].Reason, "x/y is not a valid model ID")
}

func TestCheckOpenRouterModel(t *testing.T) {
	e := rejectEnv(t, "", "", "")
	list := func(ids []string, err error) func(context.Context) ([]string, error) {
		return func(context.Context) ([]string, error) { return ids, err }
	}
	catalogHit := settings.CatalogModels()[0]
	// A catalog hit needs no list.
	assert.NoErr(t, e.checkOpenRouterModel(context.Background(), catalogHit, list(nil, errors.New("unused"))))
	// A new model missing from the build's catalog passes on the live list.
	assert.NoErr(t, e.checkOpenRouterModel(context.Background(), "new/model", list([]string{"new/model"}, nil)))
	// A list that cannot be fetched only warns.
	assert.NoErr(t, e.checkOpenRouterModel(context.Background(), "new/model", list(nil, errors.New("offline"))))
	err := e.checkOpenRouterModel(context.Background(), "deepseek/deepseek-v4", list([]string{"a/b"}, nil))
	var ee *core.ExitError
	if !errors.As(err, &ee) || ee.Code != core.ExitUsage || !strings.Contains(ee.Reason, `unknown model "deepseek/deepseek-v4"`) {
		t.Fatalf("err = %v, want exit 2 naming the model", err)
	}
}

func TestCachedModels_FetchesOnceWithinTTL(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"data":[{"id":"a/b"}]}`))
	}))
	defer srv.Close()
	home := t.TempDir()
	p := &providers.OpenAI{BaseURL: srv.URL}
	now := time.Now()
	for range 2 {
		ids, err := cachedModels(context.Background(), home, p, now)
		assert.NoErr(t, err)
		assert.Eq(t, strings.Join(ids, ","), "a/b")
	}
	assert.Eq(t, hits.Load(), int32(1))
	_, err := cachedModels(context.Background(), home, p, now.Add(modelsTTL+time.Minute))
	assert.NoErr(t, err)
	assert.Eq(t, hits.Load(), int32(2))
}

// A model the endpoint refused once fails the next run at startup with exit
// 2 and the provider's reason, without opening a session (#337, #339).
func TestCLI_RefusedModelFailsFastNextRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"deepseek/deepseek-v4 is not a valid model ID","code":400}}`))
	}))
	defer srv.Close()
	home := t.TempDir()
	env := []string{"JAS_HOME=" + home, "JAS_MODEL=deepseek/deepseek-v4", "JAS_API_KEY=k", "JAS_BASE_URL=" + srv.URL}
	_, errOut, code := runJas(t, env, "run", "task")
	assert.Eq(t, code, 1)
	sessions, _ := os.ReadDir(filepath.Join(home, sessionsDir))
	assert.Eq(t, len(sessions), 1)

	_, errOut, code = runJas(t, env, "run", "task")
	if code != 2 {
		t.Fatalf("second run exit %d, want 2: %s", code, errOut)
	}
	assert.Contains(t, errOut, "is not a valid model ID")
	sessions, _ = os.ReadDir(filepath.Join(home, sessionsDir))
	assert.Eq(t, len(sessions), 1)
}
