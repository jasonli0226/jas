package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	dirMode  = 0o700
	fileMode = 0o600
)

// UnmarshalJSON accepts string or numeric values for plain keys.
func (f *File) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	f.Values, f.Models, f.Providers = map[string]string{}, nil, nil
	for k, v := range raw {
		switch k {
		case "models":
			if err := json.Unmarshal(v, &f.Models); err != nil {
				return fmt.Errorf("models: %w", err)
			}
			continue
		case "providers":
			if err := json.Unmarshal(v, &f.Providers); err != nil {
				return fmt.Errorf("providers: %w", err)
			}
			continue
		}
		var s string
		if json.Unmarshal(v, &s) != nil {
			s = string(bytes.TrimSpace(v))
		}
		f.Values[k] = s
	}
	return nil
}

// MarshalJSON writes plain keys as strings and models as an object.
func (f File) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	for k, v := range f.Values {
		m[k] = v
	}
	if len(f.Models) > 0 {
		m["models"] = f.Models
	}
	if len(f.Providers) > 0 {
		m["providers"] = f.Providers
	}
	return json.Marshal(m)
}

// LoadFile reads path; a missing file is an empty File.
func LoadFile(path string) (File, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, nil
	}
	if err != nil {
		return File{}, err
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return File{}, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// Save writes the file atomically with mode 0600, creating the dir 0700.
func (f File) Save(path string) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(b, '\n'))
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(fileMode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// modelKey parses models.<name>.context_window.
