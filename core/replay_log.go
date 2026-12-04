package core

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

// This file holds the low-level event-log reader shared by Replay, readHead
// and cmd-side scans: a length-tolerant line scanner (a line over the 16 MiB
// limit is skipped, not fatal) and ScanEvents, its exported callback form.

const (
	eventsFileName = "events.jsonl"
	// maxLogLine bounds one event line; tool outputs can be large, and a line
	// over the limit must not be mistaken for a broken one.
	maxLogLine = 16 << 20
)

// logScanner reads newline-delimited lines with a bufio.Reader so a line
// over maxLogLine is skipped instead of aborting the whole read: the reader
// just keeps going, unlike bufio.Scanner, whose token would be too long.
type logScanner struct {
	br  *bufio.Reader
	buf []byte
	err error
}

func newLogScanner(r io.Reader) *logScanner {
	return &logScanner{br: bufio.NewReaderSize(r, 64<<10)}
}

// next returns the next line (newline stripped). over reports the line
// exceeded maxLogLine and was consumed to its end so reading can continue
// past it. ok is false at EOF or on a read error (see Err); a partial line
// before a read error is dropped.
func (s *logScanner) next() (line []byte, over, ok bool) {
	s.buf = s.buf[:0]
	for {
		chunk, err := s.br.ReadSlice('\n')
		if !over && len(s.buf)+len(chunk) > maxLogLine {
			over = true
			s.buf = s.buf[:0]
		}
		if !over {
			s.buf = append(s.buf, chunk...)
		}
		if err == bufio.ErrBufferFull {
			continue // mid-line: keep reading
		}
		if err != nil && !errors.Is(err, io.EOF) {
			s.err = err
			return nil, false, false // stop, as bufio.Scanner does; see Err
		}
		if over {
			return nil, true, true // whole oversized line consumed
		}
		if errors.Is(err, io.EOF) {
			return trimEOL(s.buf), false, len(s.buf) > 0
		}
		return trimEOL(s.buf), false, true
	}
}

func (s *logScanner) Err() error { return s.err }

// trimEOL strips one trailing \n and \r, as bufio.ScanLines would.
func trimEOL(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
		if n = len(b); n > 0 && b[n-1] == '\r' {
			b = b[:n-1]
		}
	}
	return b
}

// ScanEvents calls fn for each non-blank line of an event log with its
// 1-based line number, under the same tolerance as Replay: a line over the
// 16 MiB limit is consumed and reported with a nil raw so the caller can note
// it. raw is only valid during the call. It returns a read error, if any.
func ScanEvents(r io.Reader, fn func(line int, raw []byte)) error {
	sc := newLogScanner(r)
	n := 0
	for {
		line, over, ok := sc.next()
		if !ok {
			return sc.Err()
		}
		n++
		if over {
			fn(n, nil)
			continue
		}
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		fn(n, line)
	}
}
