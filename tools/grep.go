package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
)

const (
	grepMaxMatches  = 200
	grepMaxContext  = 10
	grepMaxFileSize = 1 << 20
	grepBinarySniff = 8 << 10
)

// Grep searches file contents with a regular expression.
type Grep struct{}

func (Grep) Name() string { return "grep" }
func (Grep) Description() string {
	return "Search project files for a regular expression and return matching lines as path:line:text. With context, also return that many lines around each match as path-line-text, with -- between separate groups."
}
func (Grep) Kind() core.Kind { return core.ReadOnly }
func (Grep) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"pattern":{"type":"string","description":"Regular expression (Go RE2 syntax)."},` +
		`"path":{"type":"string","description":"File or directory to search, relative to the project root (or absolute inside a skill's directory); defaults to the root."},` +
		`"glob":{"type":"string","description":"Only search files whose name matches this glob, e.g. *.go."},` +
		`"context":{"type":"integer","description":"Lines to show before and after each match (at most 10)."}},` +
		`"required":["pattern"]}`)
}

func (Grep) Call(ctx context.Context, p core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	var a struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
		Glob    string `json:"glob"`
		Context int    `json:"context"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return errResult("invalid arguments: %v", err)
	}
	re, err := regexp.Compile(a.Pattern)
	if err != nil {
		return errResult("invalid regex: %v", err)
	}
	if a.Glob != "" {
		if _, err := filepath.Match(a.Glob, ""); err != nil {
			return errResult("invalid glob: %v", err)
		}
	}
	if a.Path == "" {
		a.Path = "."
	}
	start, err := p.ResolveRead(a.Path)
	if err != nil {
		return pathErrResult(err), nil
	}
	if _, err := os.Stat(start); err != nil {
		return errResult("grep %s: %v", a.Path, err)
	}
	project, err := filepath.EvalSymlinks(p.Root)
	if err != nil {
		return errResult("project root: %v", err)
	}
	// Inside a read root (a skill dir) deny patterns and globs are relative
	// to it, and matches print as absolute paths the model can read back.
	scope := p.ReadScope(start)
	root := project
	if scope.Root != p.Root {
		root = scope.Root
	}
	denied := scope.DenyMatcher()
	context := min(max(a.Context, 0), grepMaxContext)
	var lines []string
	total := 0
	walkErr := filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			return nil // unreadable entry: skip
		}
		if denied(path) { // silently skip every denied entry, not just the start
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() { // also skips symlinks, which could escape the root
			return nil
		}
		if a.Glob != "" && !globMatches(a.Glob, root, path) {
			return nil
		}
		rel, rerr := filepath.Rel(project, path)
		if rerr != nil || root != project {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		grepFile(path, re, context, func(n int, text string, match bool) {
			if n == 0 { // gap between groups
				if total < grepMaxMatches && len(lines) > 0 {
					lines = append(lines, "--")
				}
				return
			}
			sep := "-"
			if match {
				total++
				sep = ":"
			}
			if total <= grepMaxMatches && (match || total < grepMaxMatches) {
				lines = append(lines, fmt.Sprintf("%s%s%d%s%s", rel, sep, n, sep, text))
			}
		})
		return nil
	})
	if walkErr != nil {
		return errResult("grep: %v", walkErr)
	}
	if total == 0 {
		return core.Result{Output: "no matches"}, nil
	}
	out := strings.Join(lines, "\n")
	if total > grepMaxMatches {
		out += fmt.Sprintf("\n[%d of %d matches]", grepMaxMatches, total)
	}
	return core.Result{Output: Truncate([]byte(out), p.OutputLimit())}, nil
}

// globMatches matches the glob against the base name, or the root-relative
// path when the glob contains a slash.
func globMatches(glob, root, path string) bool {
	target := filepath.Base(path)
	if strings.Contains(glob, "/") {
		if rel, err := filepath.Rel(root, path); err == nil {
			target = filepath.ToSlash(rel)
		}
	}
	ok, _ := filepath.Match(glob, target)
	return ok
}

// grepFile calls emit for every matching line and the context lines around
// it (match false), and with line 0 before each group of lines after the
// first; binary and oversized files are skipped.
func grepFile(path string, re *regexp.Regexp, context int, emit func(line int, text string, match bool)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > grepMaxFileSize {
		return
	}
	r := bufio.NewReaderSize(f, 64<<10)
	head, _ := r.Peek(grepBinarySniff)
	if bytes.IndexByte(head, 0) >= 0 {
		return
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return
	}
	// Collapse PEM private-key blocks first: body lines have no BEGIN header
	// of their own, so per-line redaction could never recognise them.
	sc := bufio.NewScanner(strings.NewReader(core.RedactPrivateKeys(string(data))))
	sc.Buffer(make([]byte, 0, 64<<10), grepMaxFileSize)
	var text []string
	var match []bool
	for sc.Scan() {
		text = append(text, sc.Text())
		match = append(match, re.Match(sc.Bytes()))
	}
	shown := -1 // index of the last line emitted
	for i, m := range match {
		if !m {
			continue
		}
		from := max(i-context, shown+1)
		if shown >= 0 && from > shown+1 {
			emit(0, "", false)
		}
		to := i + context
		for j := from; j <= to && j < len(text); j++ {
			if j > i && match[j] { // the next match prints its own context
				break
			}
			emit(j+1, text[j], match[j])
			shown = j
		}
	}
}
