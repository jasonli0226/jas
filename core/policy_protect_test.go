package core

import (
	"path/filepath"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

func protectRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	assert.NoErr(t, err)
	return root
}

var migrations = []ProtectRule{{Glob: "prisma/migrations/**"}}

func TestProtectedBy_NoWriteLimit(t *testing.T) {
	root := protectRoot(t)
	p := ExecPolicy{Root: root, Protect: migrations}
	r, ok := p.ProtectedBy(filepath.Join(root, "prisma/migrations/2026_init/migration.sql"))
	assert.Eq(t, ok, true)
	assert.Eq(t, r.Glob, "prisma/migrations/**")
}

func TestProtectedBy_WithAllowList(t *testing.T) {
	root := protectRoot(t)
	p := ExecPolicy{Root: root, Protect: migrations, Writes: []WriteRule{{All: []string{"prisma/**"}}}}
	_, ok := p.ProtectedBy(filepath.Join(root, "prisma/migrations/2026_init/migration.sql"))
	assert.Eq(t, ok, true)
}

func TestProtectedBy_OutsideRootOrNoMatch(t *testing.T) {
	root := protectRoot(t)
	p := ExecPolicy{Root: root, Protect: migrations}
	_, ok := p.ProtectedBy(filepath.Join(root, "src/a.ts"))
	assert.Eq(t, ok, false)
	_, ok = p.ProtectedBy(filepath.Join(filepath.Dir(root), "prisma/migrations/x.sql"))
	assert.Eq(t, ok, false)
	_, ok = ExecPolicy{Root: root}.ProtectedBy(filepath.Join(root, "prisma/migrations/x.sql"))
	assert.Eq(t, ok, false)
}

func TestProtectMessage(t *testing.T) {
	assert.Eq(t, ProtectMessage("prisma/migrations/2026_init/migration.sql", migrations[0]),
		"prisma/migrations/2026_init/migration.sql is protected by .jas/scenario.yaml (prisma/migrations/**)")
	gen := ProtectRule{Glob: "package-lock.json", Regenerate: "npm install --package-lock-only"}
	assert.Eq(t, ProtectMessage("package-lock.json", gen),
		"package-lock.json is generated; run: npm install --package-lock-only")
}

func TestProtect_DenyFloorStillWins(t *testing.T) {
	root := protectRoot(t)
	for _, prot := range [][]ProtectRule{nil, {{Glob: "dist/**"}}} {
		p := ExecPolicy{Root: root, Protect: prot}
		_, err := p.Resolve(".env")
		assert.Eq(t, err != nil, true)
	}
}

// On a case-insensitive filesystem (macOS, Windows) Prisma/migrations/x.sql
// is the protected file, so the rule must match it there and only there.
func TestProtectMatchOn_FoldsCase(t *testing.T) {
	rules := []ProtectRule{{Glob: "prisma/migrations/**"}, {Glob: "Package-Lock.json"}}
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for _, rel := range []string{"Prisma/Migrations/x.sql", "package-lock.json"} {
			_, got := protectMatchOn(goos, rules, rel)
			if got != foldsCase(goos) {
				t.Errorf("protectMatchOn(%s, %s) = %v, want %v", goos, rel, got, foldsCase(goos))
			}
		}
		r, ok := protectMatchOn(goos, rules, "prisma/migrations/x.sql")
		assert.Eq(t, ok, true)
		assert.Eq(t, r.Glob, "prisma/migrations/**") // the rule as written
	}
}
