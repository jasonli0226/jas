package scenario

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSeed(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, File), "types: [cli]\n")
	writeFile(t, filepath.Join(root, "AGENTS.md"), "use cobra\n")
	seed, err := LoadSeed(root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seed.Scenario.Types, []string{"cli"}) || seed.Conventions != "use cobra" || seed.Source != root {
		t.Errorf("seed = %+v", seed)
	}

	root2 := t.TempDir()
	writeFile(t, filepath.Join(root2, File), "types: [cli]\n")
	seed, err = LoadSeed(root2)
	if err != nil || seed.Conventions != "" {
		t.Errorf("no AGENTS.md: %+v, %v", seed, err)
	}

	seed, err = LoadSeed(t.TempDir())
	if err != nil || !reflect.DeepEqual(seed.Scenario, Scenario{}) {
		t.Errorf("no scenario: %+v, %v", seed, err)
	}
}
