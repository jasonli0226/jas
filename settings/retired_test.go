package settings

import (
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

func TestConfig_NoFarmBell(t *testing.T) {
	if _, ok := LookupKey("farm_bell"); ok {
		t.Fatal("farm_bell is retired with the farm")
	}
}

// A config written by an older jas keeps a retired key; unset removes it.
func TestFile_UnsetRetiredKey(t *testing.T) {
	f := File{Values: map[string]string{"farm_bell": "false", "model": "m"}}
	out, err := f.Unset("farm_bell")
	assert.NoErr(t, err)
	if _, ok := out.Values["farm_bell"]; ok {
		t.Fatal("farm_bell still stored")
	}
	assert.Eq(t, out.Values["model"], "m")

	if _, err := (File{}).Unset("nosuchkey"); err == nil {
		t.Fatal("unset of an unknown key that is not stored must still fail")
	}
}

func TestRun_IgnoresStoredFarmBell(t *testing.T) {
	g := File{Values: map[string]string{"farm_bell": "false", "model": "m", "provider": "ollama"}}
	_, err := Resolve(nil, envOf(nil), Layers{Global: g}).Build()
	assert.NoErr(t, err)
}
