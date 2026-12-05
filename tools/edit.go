package tools

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
)

// Edit replaces one exact occurrence of a string in a file.
type Edit struct{}

func (Edit) Name() string { return "edit" }
func (Edit) Description() string {
	return "Replace exactly one occurrence of old_string with new_string in a file. Matching is exact (including whitespace and line endings); fails if old_string is missing or matches more than once."
}
func (Edit) Kind() core.Kind { return core.Mutating }
func (Edit) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"path":{"type":"string","description":"File path, relative to the project root."},` +
		`"old_string":{"type":"string","description":"Exact text to replace; must occur exactly once."},` +
		`"new_string":{"type":"string","description":"Replacement text."}},` +
		`"required":["path","old_string","new_string"]}`)
}

// editPlan is the validated, not yet applied, result of an edit call.
type editPlan struct {
	path    string // as given by the model
	full    string
	mode    fs.FileMode
	old     string
	updated string
}

// plan reads and validates an edit call without changing anything. A non-nil
// result is the error to return to the model; a non-nil error is a cancellation.
func (Edit) plan(ctx context.Context, p core.ExecPolicy, args json.RawMessage) (editPlan, *core.Result, error) {
	fail := func(format string, a ...any) (editPlan, *core.Result, error) {
		res, _ := errResult(format, a...)
		return editPlan{}, &res, nil
	}
	var a struct {
		Path      string  `json:"path"`
		OldString string  `json:"old_string"`
		NewString *string `json:"new_string"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return fail("invalid arguments: %v", err)
	}
	if a.OldString == "" {
		return fail("old_string must not be empty")
	}
	if a.NewString == nil {
		return fail("invalid arguments: new_string is required")
	}
	full, err := p.Resolve(a.Path)
	if err != nil {
		res := pathErrResult(err)
		return editPlan{}, &res, nil
	}
	if res, refused := protectResult(p, full); refused {
		return editPlan{}, &res, nil
	}
	if !p.WriteAllowed(full) {
		res := writeLimitResult(a.Path)
		return editPlan{}, &res, nil
	}
	if res, refused := refuseRedacted(p, full, a.OldString, *a.NewString); refused {
		return editPlan{}, &res, nil
	}
	info, err := os.Stat(full)
	if err != nil {
		return fail("edit %s: %v", a.Path, err)
	}
	if !info.Mode().IsRegular() {
		return fail("edit %s: not a regular file", a.Path)
	}
	data, err := readFileCtx(ctx, full)
	if err != nil {
		if ok, cerr := cancelled(ctx, "edit"); ok {
			return editPlan{}, nil, cerr
		}
		return fail("edit %s: %v", a.Path, err)
	}
	content := string(data)
	switch n := strings.Count(content, a.OldString); n {
	case 0:
		return fail("old_string not found in %s", a.Path)
	case 1:
	default:
		return fail("old_string matches %d times in %s; include more surrounding context", n, a.Path)
	}
	updated := strings.Replace(content, a.OldString, *a.NewString, 1)
	return editPlan{path: a.Path, full: full, mode: info.Mode().Perm(), old: content, updated: updated}, nil, nil
}

func (e Edit) Call(ctx context.Context, p core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	pl, res, err := e.plan(ctx, p, args)
	if err != nil {
		return core.Result{}, err
	}
	if res != nil {
		return *res, nil
	}
	if err := atomicWrite(ctx, pl.full, []byte(pl.updated), pl.mode); err != nil {
		if ok, cerr := cancelled(ctx, "edit"); ok {
			return core.Result{}, cerr
		}
		return errResult("edit %s: %v", pl.path, err)
	}
	return core.Result{
		Output: "edited " + pl.path,
		Change: pl.change(),
	}, nil
}

// Preview reports what Call would change, without writing.
func (e Edit) Preview(ctx context.Context, p core.ExecPolicy, args json.RawMessage) (*core.Change, error) {
	pl, res, err := e.plan(ctx, p, args)
	if err != nil {
		return nil, err
	}
	if res != nil {
		return nil, errors.New(res.Output)
	}
	return pl.change(), nil
}

// change is the edit's diff source. It is screen-only: the diff's context
// lines are file content the model never sent.
func (pl editPlan) change() *core.Change {
	return diffChange(&core.Change{Path: pl.path, Old: pl.old, New: pl.updated, ScreenOnly: true})
}

// diffChange returns ch, or nil when either side is binary (holds a NUL
// byte): such a file shows no diff.
func diffChange(ch *core.Change) *core.Change {
	if strings.ContainsRune(ch.Old, 0) || strings.ContainsRune(ch.New, 0) {
		return nil
	}
	return ch
}
