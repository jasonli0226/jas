package tasks

import (
	"io"
	"os"
	"sync"
)

// logFile is a task's output log, kept at most max bytes: when a write would
// cross the bound, the file is rewritten with its newest half and the
// dropped byte count grows. RunShell has no output cap, so this is it.
type logFile struct {
	mu      sync.Mutex
	f       *os.File
	max     int64
	size    int64
	dropped int64
}

// openLogFile creates (or truncates) the log at path, bounded to max bytes.
func openLogFile(path string, max int64) (*logFile, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	return &logFile{f: f, max: max}, nil
}

func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(p)
	half := l.max / 2
	if int64(n) >= half {
		// The write alone fills the kept half: keep only its newest bytes.
		l.dropped += l.size + int64(n) - half
		if err := l.rewrite(p[int64(n)-half:]); err != nil {
			return 0, err
		}
		return n, nil
	}
	if l.size+int64(n) > l.max {
		if err := l.keepNewest(half); err != nil {
			return 0, err
		}
	}
	w, err := l.f.Write(p)
	l.size += int64(w)
	return w, err
}

// keepNewest rewrites the file with its last keep bytes.
func (l *logFile) keepNewest(keep int64) error {
	tail := make([]byte, keep)
	if _, err := l.f.ReadAt(tail, l.size-keep); err != nil && err != io.EOF {
		return err
	}
	l.dropped += l.size - keep
	return l.rewrite(tail)
}

// rewrite replaces the file's contents with b.
func (l *logFile) rewrite(b []byte) error {
	if err := l.f.Truncate(0); err != nil {
		return err
	}
	if _, err := l.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	w, err := l.f.Write(b)
	l.size = int64(w)
	return err
}

// Dropped is how many output bytes the bound discarded.
func (l *logFile) Dropped() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dropped
}

func (l *logFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}
