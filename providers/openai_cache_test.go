package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

func TestCacheWanted(t *testing.T) {
	cases := []struct {
		model string
		or    bool
		mode  CacheMode
		want  bool
	}{
		{"anthropic/claude-sonnet-5", true, CacheAuto, true},
		{"claude-sonnet-5", false, CacheAuto, true},
		{"Anthropic/Claude-Sonnet-5", true, "", true},
		{"google/gemini-3-pro", true, CacheAuto, true},
		{"gemini-3-pro", false, CacheAuto, false},
		{"z-ai/glm-5.3", true, CacheAuto, false},
		{"z-ai/glm-5.3", true, CacheOn, true},
		{"anthropic/claude-sonnet-5", true, CacheOff, false},
	}
	for _, c := range cases {
		if got := cacheWanted(c.model, c.or, c.mode); got != c.want {
			t.Errorf("cacheWanted(%q, %v, %q) = %v, want %v", c.model, c.or, c.mode, got, c.want)
		}
	}
}

func userMsg(s string) Message {
	return Message{Role: RoleUser, Content: []ContentBlock{{Type: BlockText, Text: s}}}
}

func assistantMsg(s string) Message {
	return Message{Role: RoleAssistant, Content: []ContentBlock{{Type: BlockText, Text: s}}}
}

// wireJSON marshals the encoded request and returns it with its messages
// decoded generically, so tests can tell a string content from parts.
func wireJSON(t *testing.T, req Request, openRouter bool, mode CacheMode) (string, []map[string]any) {
	t.Helper()
	b, err := json.Marshal(encodeRequest(req, openRouter, mode))
	assert.NoErr(t, err)
	var w struct {
		Messages []map[string]any `json:"messages"`
	}
	assert.NoErr(t, json.Unmarshal(b, &w))
	return string(b), w.Messages
}

// marked reports whether a decoded wire message carries a cache marker.
func marked(m map[string]any) bool {
	parts, ok := m["content"].([]any)
	if !ok || len(parts) != 1 {
		return false
	}
	cc, ok := parts[0].(map[string]any)["cache_control"].(map[string]any)
	return ok && cc["type"] == "ephemeral"
}

func TestEncode_CacheMarkers(t *testing.T) {
	req := Request{Model: "anthropic/claude-sonnet-5", System: "sys",
		Messages: []Message{userMsg("a"), assistantMsg("b"), userMsg("c")}}
	raw, msgs := wireJSON(t, req, true, CacheAuto)
	assert.Eq(t, len(msgs), 4)
	assert.Eq(t, marked(msgs[0]), true)
	assert.Eq(t, msgs[0]["content"].([]any)[0].(map[string]any)["text"], any("sys"))
	assert.Eq(t, msgs[1]["content"], any("a"))
	assert.Eq(t, marked(msgs[2]), true)
	assert.Eq(t, marked(msgs[3]), true)
	assert.Eq(t, msgs[3]["content"].([]any)[0].(map[string]any)["text"], any("c"))
	assert.Eq(t, strings.Count(raw, "cache_control"), 3)
}

func TestEncode_NoCacheUnchanged(t *testing.T) {
	req := Request{Model: "z-ai/glm-5.3", System: "sys",
		Messages: []Message{userMsg("a"), assistantMsg("b"), userMsg("c")}}
	auto, _ := wireJSON(t, req, true, CacheAuto)
	off, _ := wireJSON(t, req, true, CacheOff)
	assert.Eq(t, auto, off)
	assert.Contains(t, auto, `"content":"sys"`)
	assert.NotContains(t, auto, "cache_control")
}

func TestEncode_GeminiOnlyOnOpenRouter(t *testing.T) {
	req := Request{Model: "google/gemini-3-pro", System: "sys", Messages: []Message{userMsg("a")}}
	or, _ := wireJSON(t, req, true, CacheAuto)
	assert.Contains(t, or, "cache_control")
	other, _ := wireJSON(t, req, false, CacheAuto)
	assert.NotContains(t, other, "cache_control")
}

func TestEncode_CacheEdgeCases(t *testing.T) {
	const claude = "anthropic/claude-sonnet-5"
	t.Run("no system", func(t *testing.T) {
		raw, msgs := wireJSON(t, Request{Model: claude,
			Messages: []Message{userMsg("a"), assistantMsg("b"), userMsg("c")}}, true, CacheAuto)
		assert.Eq(t, strings.Count(raw, "cache_control"), 2)
		assert.Eq(t, marked(msgs[0]), false)
		assert.Eq(t, marked(msgs[1]), true)
		assert.Eq(t, marked(msgs[2]), true)
	})
	t.Run("system and one message", func(t *testing.T) {
		raw, msgs := wireJSON(t, Request{Model: claude, System: "sys",
			Messages: []Message{userMsg("a")}}, true, CacheAuto)
		assert.Eq(t, strings.Count(raw, "cache_control"), 2)
		assert.Eq(t, marked(msgs[0]), true)
		assert.Eq(t, marked(msgs[1]), true)
	})
	t.Run("last message only tool calls", func(t *testing.T) {
		call := Message{Role: RoleAssistant, Content: []ContentBlock{
			{Type: BlockToolUse, ToolUseID: "c1", Name: "read", Input: json.RawMessage(`{}`)}}}
		raw, msgs := wireJSON(t, Request{Model: claude, System: "sys",
			Messages: []Message{userMsg("a"), call}}, true, CacheAuto)
		assert.Eq(t, strings.Count(raw, "cache_control"), 2)
		assert.Eq(t, marked(msgs[1]), true)
		_, hasContent := msgs[2]["content"]
		assert.Eq(t, hasContent, false)
		assert.Eq(t, len(msgs[2]["tool_calls"].([]any)), 1)
	})
	t.Run("tool result last", func(t *testing.T) {
		call := Message{Role: RoleAssistant, Content: []ContentBlock{
			{Type: BlockToolUse, ToolUseID: "c1", Name: "read", Input: json.RawMessage(`{}`)}}}
		res := Message{Role: RoleUser, Content: []ContentBlock{
			{Type: BlockToolResult, ToolUseID: "c1", Text: "out"}}}
		_, msgs := wireJSON(t, Request{Model: claude, System: "sys",
			Messages: []Message{userMsg("a"), call, res}}, true, CacheAuto)
		last := msgs[len(msgs)-1]
		assert.Eq(t, last["role"], any("tool"))
		assert.Eq(t, marked(last), true)
	})
	t.Run("empty", func(t *testing.T) {
		raw, _ := wireJSON(t, Request{Model: claude}, true, CacheAuto)
		assert.NotContains(t, raw, "cache_control")
	})
}

// A 400 on a request that carried markers names the setting that turns
// them off; one without markers does not.
func TestOpenAI_CacheRefusalHint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"Extra inputs are not permitted: cache_control"}}`))
	}))
	defer srv.Close()
	p := &OpenAI{BaseURL: srv.URL}
	for _, c := range []struct {
		model string
		hint  bool
	}{{"claude-sonnet-5", true}, {"z-ai/glm-5.3", false}} {
		_, errc := p.Stream(context.Background(), Request{Model: c.model, System: "sys", Messages: []Message{userMsg("a")}})
		err := <-errc
		var herr *HTTPError
		if !errors.As(err, &herr) || herr.Status != http.StatusBadRequest {
			t.Fatalf("%s: err = %v, want an HTTPError 400", c.model, err)
		}
		assert.Eq(t, strings.Contains(err.Error(), "prompt_cache: off"), c.hint)
	}
}
