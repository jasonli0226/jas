package tools

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	newFileMode fs.FileMode = 0o644
	newDirMode  fs.FileMode = 0o755
)

// renameFile is the rename used by atomicWrite; tests swap it to inject failures.
var renameFile = os.Rename

// atomicWrite writes data to path via a temp file in the same directory,
// fsyncs it, renames it over path, then fsyncs the directory (unix only).
// On any failure, including ctx ending before the rename, the original file
// is untouched and the temp file is removed.
func atomicWrite(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".jas-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return cleanup(err)
	}
	if err := copyCtx(ctx, tmp, bytes.NewReader(data)); err != nil {
		return cleanup(err)
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := ctx.Err(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := renameFile(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return syncDir(dir)
}
