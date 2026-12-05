package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
)

// Read returns the contents of a file.
type Read struct{}

func (Read) Name() string { return "read" }
func (Read) Description() string {
	return "Read a text file from the project, optionally from a 1-based line offset for a limited number of lines. Each output line starts with its line number and a tab (cat -n style); that prefix is not part of the file. Prefer reading a whole file once over many small slices of it."
}
func (Read) Kind() core.Kind { return core.ReadOnly }
func (Read) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"path":{"type":"string","description":"File path, relative to the project root, or an absolute path inside a skill's directory."},` +
		`"offset":{"type":"integer","description":"1-based line to start at."},` +
		`"limit":{"type":"integer","description":"Maximum number of lines to return."}},` +
		`"required":["path"]}`)
}

func (Read) Call(ctx context.Context, p core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	var a struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return errResult("invalid arguments: %v", err)
	}
	full, err := p.ResolveRead(a.Path)
	if err != nil {
		return pathErrResult(err), nil
	}
	info, err := os.Stat(full)
	if err != nil {
		return errResult("read %s: %v", a.Path, err)
	}
	if !info.Mode().IsRegular() {
		return errResult("read %s: not a regular file", a.Path)
	}
	data, err := readFileCtx(ctx, full)
	if err != nil {
		if ok, cerr := cancelled(ctx, "read"); ok {
			return core.Result{}, cerr
		}
		return errResult("read %s: %v", a.Path, err)
	}
	// Redact key blocks over the whole file: a slice may start after BEGIN.
	data = []byte(core.RedactPrivateKeys(string(data)))
	first := max(a.Offset, 1)
	if a.Offset > 1 || a.Limit > 0 {
		data = sliceLines(data, a.Offset, a.Limit)
	}
	return core.Result{Output: Truncate(numberLines(data, first), p.OutputLimit())}, nil
}

// numberLines prefixes each line with its 1-based number (starting at first)
// and a tab, as cat -n does, so the model can cite and re-read exact lines.
func numberLines(data []byte, first int) []byte {
	if len(data) == 0 {
		return data
	}
	var b bytes.Buffer
	for i, line := range strings.SplitAfter(string(data), "\n") {
		if line == "" { // after a final newline
			break
		}
		fmt.Fprintf(&b, "%6d\t%s", first+i, line)
	}
	return b.Bytes()
}

// sliceLines keeps lines [offset, offset+limit) (1-based); limit <= 0 means to the end.
func sliceLines(data []byte, offset, limit int) []byte {
	if offset < 1 {
		offset = 1
	}
	lines := strings.SplitAfter(string(data), "\n")
	if offset > len(lines) {
		return nil
	}
	lines = lines[offset-1:]
	if limit > 0 && limit < len(lines) {
		lines = lines[:limit]
	}
	return []byte(strings.Join(lines, ""))
}

// Ls lists a directory.
type Ls struct{}

func (Ls) Name() string { return "ls" }
func (Ls) Description() string {
	return "List the entries of a directory in the project, with directories suffixed by a slash."
}
func (Ls) Kind() core.Kind { return core.ReadOnly }
func (Ls) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"path":{"type":"string","description":"Directory path, relative to the project root (or absolute inside a skill's directory); defaults to the root."}},` +
		`"required":[]}`)
}

func (Ls) Call(ctx context.Context, p core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	var a struct {
		Path string `json:"path"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return errResult("invalid arguments: %v", err)
		}
	}
	if a.Path == "" {
		a.Path = "."
	}
	full, err := p.ResolveRead(a.Path)
	if err != nil {
		return pathErrResult(err), nil
	}
	scope := p.ReadScope(full)
	if ok, cerr := cancelled(ctx, "ls"); ok {
		return core.Result{}, cerr
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return errResult("ls %s: %v", a.Path, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if ok, cerr := cancelled(ctx, "ls"); ok {
			return core.Result{}, cerr
		}
		n := e.Name()
		if scope.Denied(filepath.Join(full, n)) { // also follows a symlink entry to its target
			continue
		}
		if e.IsDir() {
			n += "/"
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return core.Result{Output: Truncate([]byte(strings.Join(names, "\n")), p.OutputLimit())}, nil
}
