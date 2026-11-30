package scenario

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const nestExample = `
types:  [server]
stacks: [typescript, nestjs, prisma, postgres]

check: npx prisma validate && npm run lint && npm test

edit_check:
  - {glob: "**/*.{ts,tsx}", run: "npx prettier --check {file}"}

protect:
  - "prisma/migrations/**"
  - "dist/**"

generated:
  - {path: package-lock.json, regenerate: "npm install --package-lock-only --no-audit --no-fund"}

tools:
  generate: {run: "npx prisma generate", description: "regenerate the Prisma client"}
  migrate:  {run: "npx prisma migrate dev", approve: always, description: "create and apply a dev migration"}
  build:    {run: "npm run build"}
  lint:     {run: "npm run lint"}
`

func TestParse_Empty(t *testing.T) {
	for _, in := range []string{"", "# only a comment\n"} {
		s, err := Parse([]byte(in))
		if err != nil {
			t.Fatalf("Parse(%q): %v", in, err)
		}
		if !reflect.DeepEqual(s, Scenario{}) {
			t.Errorf("Parse(%q) = %+v, want zero", in, s)
		}
	}
}

func TestParse_FullExample(t *testing.T) {
	s, err := Parse([]byte(nestExample))
	if err != nil {
		t.Fatal(err)
	}
	if s.Tools["migrate"].Approve != "always" {
		t.Errorf("migrate approve = %q", s.Tools["migrate"].Approve)
	}
	if s.Tools["build"].Timeout != 0 {
		t.Errorf("build timeout = %v", s.Tools["build"].Timeout)
	}
	if len(s.EditCheck) != 1 {
		t.Errorf("edit_check len = %d", len(s.EditCheck))
	}
}

func TestParse_ToolTimeout(t *testing.T) {
	s, err := Parse([]byte("tools: {train: {run: x, timeout: 2h}}"))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Tools["train"].Timeout; got != 2*time.Hour {
		t.Errorf("timeout = %v", got)
	}
	_, err = Parse([]byte("tools: {train: {run: x, timeout: soon}}"))
	if err == nil || !strings.Contains(err.Error(), "tools.train.timeout") {
		t.Errorf("err = %v", err)
	}
}

func TestParse_Errors(t *testing.T) {
	cases := []struct{ in, want string }{
		{`mcp: {}`, "mcp"},
		{`types: [mobile]`, "types"},
		{`types: [mobile]`, "web, server, cli, library, ml, infra, other"},
		{`check: "  "`, "check"},
		{`edit_check: [{glob: "**/*.go", run: ""}]`, "edit_check[0].run"},
		{`edit_check: [{glob: "[", run: x}]`, "edit_check[0].glob"},
		{`tools: {Build: {run: x}}`, "tools.Build"},
		{`tools: {b: {run: ""}}`, "tools.b.run"},
		{`tools: {b: {run: x, approve: sometimes}}`, "tools.b.approve"},
		{`protect: ["../secret"]`, "protect[0]"},
		{`protect: ["/etc/**"]`, "protect[0]"},
		{`generated: [{path: ../x, regenerate: y}]`, "generated[0].path"},
		{`generated: [{path: x, regenerate: ""}]`, "generated[0].regenerate"},
	}
	for _, c := range cases {
		_, err := Parse([]byte(c.in))
		if err == nil {
			t.Errorf("%s: want error", c.in)
			continue
		}
		if !strings.Contains(err.Error(), "scenario.yaml") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %q, want scenario.yaml and %q", c.in, err, c.want)
		}
	}
}

func TestSummary(t *testing.T) {
	s, err := Parse([]byte(nestExample))
	if err != nil {
		t.Fatal(err)
	}
	want := "Repo: server (typescript, nestjs, prisma, postgres). Protected: prisma/migrations/**, dist/**. Check: npx prisma validate && npm run lint && npm test."
	if got := s.Summary(); got != want {
		t.Errorf("Summary = %q", got)
	}
	if got := (Scenario{}).Summary(); got != "" {
		t.Errorf("empty Summary = %q", got)
	}
	if got := (Scenario{Check: "make test"}).Summary(); got != "Check: make test." {
		t.Errorf("check-only Summary = %q", got)
	}
}

func TestCommands(t *testing.T) {
	s, err := Parse([]byte(nestExample))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"npx prisma validate && npm run lint && npm test",
		"npx prettier --check {file}",
		"npm install --package-lock-only --no-audit --no-fund",
		"npm run build",
		"npx prisma generate",
		"npm run lint",
		"npx prisma migrate dev",
	}
	if got := s.Commands(); !reflect.DeepEqual(got, want) {
		t.Errorf("Commands = %q", got)
	}
}

func TestAlways(t *testing.T) {
	s, _ := Parse([]byte(nestExample))
	if !s.Always("migrate") || s.Always("build") || s.Always("nope") {
		t.Error("Always wrong")
	}
}

func TestLoad_Absent(t *testing.T) {
	s, raw, err := Load(t.TempDir())
	if s != nil || raw != nil || err != nil {
		t.Errorf("got %v, %v, %v", s, raw, err)
	}
}

func TestLoad_Present(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".jas"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, File), []byte("check: make\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, raw, err := Load(root)
	if err != nil || s == nil || s.Check != "make" || s.Hash == "" || string(raw) != "check: make\n" {
		t.Errorf("got %+v, %q, %v", s, raw, err)
	}
}

func TestParse_NormalizesPaths(t *testing.T) {
	s, err := Parse([]byte(`
protect: ["./dist/**", "build/", "./a//b/*.sql"]
edit_check: [{glob: "./src/*.go", run: x}]
generated: [{path: ./package-lock.json, regenerate: y}, {path: "sub//go.sum", regenerate: z}]
`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dist/**", "build", "a/b/*.sql"}; !reflect.DeepEqual(s.Protect, want) {
		t.Errorf("protect = %q, want %q", s.Protect, want)
	}
	if got := s.EditCheck[0].Glob; got != "src/*.go" {
		t.Errorf("edit_check glob = %q", got)
	}
	if got := []string{s.Generated[0].Path, s.Generated[1].Path}; !reflect.DeepEqual(got, []string{"package-lock.json", "sub/go.sum"}) {
		t.Errorf("generated = %q", got)
	}
}

func TestParse_PathErrors(t *testing.T) {
	cases := []struct{ in, want string }{
		{`protect: [""]`, "protect[0]"},
		{`protect: ["  "]`, "protect[0]"},
		{`protect: ["./"]`, "protect[0]"},
		{`protect: ["dist/**", "./dist/**"]`, "protect[1]"},
		{`generated: [{path: "./", regenerate: y}]`, "generated[0].path"},
		{`generated: [{path: 'C:\x', regenerate: y}]`, "generated[0].path"},
		{`generated: [{path: '\x', regenerate: y}]`, "generated[0].path"},
		{`generated: [{path: a, regenerate: y}, {path: ./a, regenerate: z}]`, "generated[1].path"},
	}
	for _, c := range cases {
		_, err := Parse([]byte(c.in))
		if err == nil {
			t.Errorf("%s: want error", c.in)
			continue
		}
		if !strings.Contains(err.Error(), "scenario.yaml") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %q, want scenario.yaml and %q", c.in, err, c.want)
		}
	}
}
