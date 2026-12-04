package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonli0226/jas-agent/providers"
)

// This file holds the session-picker side of the event log: listing saved
// sessions for a root and reading just a file's head (start, first user
// message, latest title). The conversation rebuild lives in replay.go.

// SessionInfo describes one saved session for a picker.
type SessionInfo struct {
	Path         string
	ID           string    // directory name
	Started      time.Time // session_started ts
	FirstMessage string    // first user_message text, one line, ≤80 runes
	Title        string    // latest title; "" when none is set
}

// ListSessions returns up to limit sessions under sessionsDir whose root is
// root, newest first by file mtime (limit <= 0 means all). Sessions with no
// user message yet are left out. A missing sessionsDir is an empty list.
func ListSessions(sessionsDir, root string, limit int) ([]SessionInfo, error) {
	entries, err := os.ReadDir(sessionsDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	type cand struct {
		path, id string
		mtime    time.Time
	}
	var cands []cand
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(sessionsDir, e.Name(), eventsFileName)
		if fi, err := os.Stat(p); err == nil {
			cands = append(cands, cand{p, e.Name(), fi.ModTime()})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].mtime.After(cands[j].mtime) })

	var out []SessionInfo
	for _, c := range cands {
		if limit > 0 && len(out) >= limit {
			break
		}
		info, sessRoot, ok := readHead(c.path)
		if !ok || !samePath(sessRoot, root) {
			continue
		}
		info.Path, info.ID = c.path, c.id
		out = append(out, info)
	}
	return out, nil
}

// titledMarker is how a session_titled line spells its type; readHead
// decodes only lines holding it once the first user message is found.
var titledMarker = []byte(`"type":"` + EvSessionTitled + `"`)

// readHead reads a session file's start, first user_message and latest
// title. A title can be set at any point, so the whole file is scanned, but
// past the first user message only title lines are decoded. ok is false when
// the file has no session_started or no user message.
func readHead(path string) (info SessionInfo, root string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return info, "", false
	}
	defer f.Close()
	started := false
	sc := newLogScanner(f)
	for {
		line, over, more := sc.next()
		if !more {
			break
		}
		if over {
			continue // oversized line: not a head event
		}
		if ok && !bytes.Contains(line, titledMarker) {
			continue
		}
		var ev replayLine
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		switch ev.Type {
		case EvSessionStarted:
			if !started {
				root, info.Started, info.Title = ev.Root, ev.TS, ev.Title
			}
			started = true
		case EvSessionTitled:
			info.Title = ev.Title
		case EvUserMessage:
			if !started || ok {
				continue
			}
			info.FirstMessage = blocksLine(ev.Content, firstMsgRunes)
			ok = true
		}
	}
	return info, root, ok
}

// blocksLine joins the text blocks, collapses whitespace and cuts to max runes.
func blocksLine(content []wireBlock, max int) string {
	var parts []string
	for _, b := range content {
		if b.Type == providers.BlockText {
			parts = append(parts, b.Text)
		}
	}
	rs := []rune(strings.Join(strings.Fields(strings.Join(parts, " ")), " "))
	if len(rs) > max {
		rs = append(rs[:max-1], '…')
	}
	return string(rs)
}

// canonPath resolves symlinks so two spellings of one directory compare equal.
func canonPath(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}
