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
