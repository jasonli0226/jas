package sessions

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Stale reports whether r should no longer be treated as a peer. alive
// reports whether a pid on this host is running.
func Stale(r Record, now time.Time, host string, alive func(pid int) bool) bool {
	age := now.Sub(r.Heartbeat)
	if r.State == StateEnded {
		return age > endedKeep
	}
	if age <= staleAfter {
		return false
	}
	return age > staleAlways || (r.Host == host && !alive(r.PID))
}

// read loads every record in dir, skipping unreadable files.
func read(dir string) ([]Record, []string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var recs []Record
	var paths []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var r Record
		if json.Unmarshal(b, &r) != nil {
			continue
		}
		recs, paths = append(recs, r), append(paths, p)
	}
	return recs, paths, nil
}

// List returns the records in dir that are not stale.
func List(dir string, now time.Time) ([]Record, error) {
	recs, _, err := read(dir)
	if err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	var out []Record
	for _, r := range recs {
		if !Stale(r, now, host, Alive) {
			out = append(out, r)
		}
	}
	return out, nil
}

// Prune deletes stale records and returns how many it removed.
func Prune(dir string, now time.Time) (int, error) {
	recs, paths, err := read(dir)
	if err != nil {
		return 0, err
	}
	host, _ := os.Hostname()
	n := 0
	for i, r := range recs {
		if Stale(r, now, host, Alive) {
			if err := os.Remove(paths[i]); err == nil {
				n++
			}
		}
	}
	return n, nil
}
