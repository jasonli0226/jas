package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/settings"
)

const (
	// rejectsFile remembers model ids and reasoning efforts an endpoint
	// refused with HTTP 400, so the next run need not pay for the same 400.
	rejectsFile = "provider-rejects.json"
	rejectTTL   = 7 * 24 * time.Hour
	// modelsCacheFile holds OpenRouter's model ids, refreshed after modelsTTL.
	modelsCacheFile = "openrouter-models.json"
	modelsTTL       = 24 * time.Hour
	modelsTimeout   = 10 * time.Second
)

// reject is one remembered refusal: the provider's message and when.
type reject struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// rejectStore is the rejects file: refusals keyed by rejectKey.
type rejectStore struct {
	Models  map[string]reject `json:"models,omitempty"`
	Efforts map[string]reject `json:"efforts,omitempty"`
}

// rejectKey names a model (and effort) on one endpoint: an id rejected by
// one provider may be valid on another.
func rejectKey(baseURL string, parts ...string) string {
	return strings.Join(append([]string{strings.TrimRight(baseURL, "/")}, parts...), " ")
}

// loadRejects reads the rejects file, dropping entries older than
// rejectTTL. A missing or unreadable file is an empty store: the file only
// saves a round trip.
func loadRejects(home string, now time.Time) rejectStore {
	var s rejectStore
	if b, err := os.ReadFile(filepath.Join(home, rejectsFile)); err == nil {
		_ = json.Unmarshal(b, &s) // a corrupt file is rewritten on the next record
	}
	fresh := func(m map[string]reject) map[string]reject {
		out := map[string]reject{}
		for k, r := range m {
			if now.Sub(r.At) < rejectTTL {
				out[k] = r
			}
		}
		return out
	}
	return rejectStore{Models: fresh(s.Models), Efforts: fresh(s.Efforts)}
}

// rejectsMu serializes this process's read-modify-write of the rejects
// file; its sessions share one home. Two processes writing at once can
// lose an entry, which costs one repeated 400.
var rejectsMu sync.Mutex

// recordReject adds one refusal to the rejects file.
func recordReject(home string, kind providers.RejectKind, baseURL, model, effort, reason string, now time.Time) error {
	rejectsMu.Lock()
	defer rejectsMu.Unlock()
	s := loadRejects(home, now)
	r := reject{Reason: reason, At: now.UTC()}
	switch kind {
	case providers.RejectModel:
		s.Models[rejectKey(baseURL, model)] = r
	case providers.RejectEffort:
		s.Efforts[rejectKey(baseURL, model, effort)] = r
	default:
		return fmt.Errorf("unknown reject kind %q", kind)
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(home, rejectsFile), append(b, '\n'))
}

// writeFileAtomic replaces path through a temp file and rename, so a
// concurrent reader never sees half a file.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// newProvider builds the Chat Completions client for an endpoint. It
// leaves off the efforts this endpoint refused within rejectTTL. Its 400
// refusals of a model id or reasoning effort are recorded in the rejects
// file and, when warn is set, warned about (the chat passes nil: stderr
// would tear its inline screen).
func newProvider(home, baseURL, key string, cache providers.CacheMode, redact func(string) string, warn func(string)) *providers.OpenAI {
	p := &providers.OpenAI{BaseURL: baseURL, APIKey: key, IdleTimeout: sseIdleTimeout, PromptCache: cache}
	prefix := rejectKey(baseURL) + " "
	for k := range loadRejects(home, time.Now()).Efforts {
		if model, effort, ok := strings.Cut(strings.TrimPrefix(k, prefix), " "); ok && strings.HasPrefix(k, prefix) {
			p.SkipEffort(model, effort)
		}
	}
	p.OnReject = func(kind providers.RejectKind, model, effort, reason string) {
		reason = redact(reason)
		err := recordReject(home, kind, baseURL, model, effort, reason, time.Now())
		if warn == nil {
			return
		}
		switch kind {
		case providers.RejectEffort:
			warn(fmt.Sprintf("model %s refused reasoning_effort %q (%s); continuing without it", model, effort, reason))
		case providers.RejectModel:
			warn(fmt.Sprintf("%s refused model %q; the next jas run with it exits 2 for %s (delete its entry in %s to retry sooner)",
				baseURL, model, rejectTTL, filepath.Join(home, rejectsFile)))
		}
		if err != nil {
			warn("remember provider refusal: " + err.Error())
		}
	}
	return p
}

// checkModel runs before jas run opens its log. A model the endpoint
// refused within rejectTTL, or an id OpenRouter does not list, is a usage
// error; a remembered effort refusal drops the effort up front.
func (e *env) checkModel(ctx context.Context, p *providers.OpenAI) error {
	model, baseURL := e.cfg.Model, e.cfg.BaseURL
	s := loadRejects(e.home, time.Now())
	if r, ok := s.Models[rejectKey(baseURL, model)]; ok {
		return usageErr("model %q was refused by %s on %s: %s (remembered in %s for %s; delete the entry to retry sooner)",
			model, baseURL, r.At.Format(time.DateOnly), r.Reason, filepath.Join(e.home, rejectsFile), rejectTTL)
	}
	if effort := e.cfg.ReasoningEffort; effort != "" {
		if r, ok := s.Efforts[rejectKey(baseURL, model, effort)]; ok { // newProvider already skips it
			e.warn(fmt.Sprintf("model %s refused reasoning_effort %q on %s (%s); sending none", model, effort, r.At.Format(time.DateOnly), r.Reason))
		}
	}
	if !isOpenRouter(baseURL) {
		return nil
	}
	return e.checkOpenRouterModel(ctx, model, func(ctx context.Context) ([]string, error) {
		return cachedModels(ctx, e.home, p, time.Now())
	})
}

// checkOpenRouterModel fails when model is neither in the embedded catalog
// nor in OpenRouter's live list. A list that cannot be fetched is a warning:
// the check only saves a failed request.
func (e *env) checkOpenRouterModel(ctx context.Context, model string, list func(context.Context) ([]string, error)) error {
	if settings.InCatalog(model) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	ids, err := list(ctx)
	if err != nil {
		e.warn("could not check model id against OpenRouter's list: " + err.Error())
		return nil
	}
	if !slices.Contains(ids, model) {
		return usageErr("unknown model %q: OpenRouter does not list it (see https://openrouter.ai/models)", model)
	}
	return nil
}

func isOpenRouter(baseURL string) bool {
	return strings.Contains(baseURL, "openrouter.ai")
}

// modelsCache is the cached OpenRouter model list.
type modelsCache struct {
	At  time.Time `json:"at"`
	IDs []string  `json:"ids"`
}

// cachedModels returns OpenRouter's model ids from <home>/cache, fetching
// and storing them when the cache is missing or older than modelsTTL.
func cachedModels(ctx context.Context, home string, p *providers.OpenAI, now time.Time) ([]string, error) {
	path := filepath.Join(home, "cache", modelsCacheFile)
	var c modelsCache
	b, err := os.ReadFile(path)
	if err == nil && json.Unmarshal(b, &c) == nil && now.Sub(c.At) < modelsTTL && len(c.IDs) > 0 {
		return c.IDs, nil
	}
	ids, err := p.Models(ctx)
	if err != nil {
		return nil, err
	}
	if b, err := json.Marshal(modelsCache{At: now.UTC(), IDs: ids}); err == nil {
		_ = writeFileAtomic(path, b) // a failed write only costs a refetch
	}
	return ids, nil
}
