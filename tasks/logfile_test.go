package tasks

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

func TestLogFile_Bounded(t *testing.T) {
	const bound = 1000
	path := filepath.Join(t.TempDir(), "1.log")
	lf, err := openLogFile(path, bound)
	assert.NoErr(t, err)
	line := []byte("0123456789abcdef\n")
	for written := 0; written < 3*bound; written += len(line) {
		_, err := lf.Write(line)
		assert.NoErr(t, err)
	}
	_, err = lf.Write(bytes.Repeat([]byte("z"), 2*bound)) // one write past the bound
	assert.NoErr(t, err)
	last := []byte("the last bytes written\n")
	_, err = lf.Write(last)
	assert.NoErr(t, err)
	assert.NoErr(t, lf.Close())

	b, err := os.ReadFile(path)
	assert.NoErr(t, err)
	if len(b) > bound {
		t.Fatalf("log is %d bytes, bound %d", len(b), bound)
	}
	assert.Eq(t, bytes.HasSuffix(b, last), true)
	assert.Eq(t, lf.Dropped() > 0, true)
}
