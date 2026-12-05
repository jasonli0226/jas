package memory

import "fmt"

// Mode is the resolved memory setting for a run.
type Mode int

const (
	ModeOn Mode = iota
	ModeRead
	ModeOff
	// ModeOffRefused is ModeOff for a session that still knows its memory
	// dirs (the interactive chat, whose home lift could otherwise be
	// approved into): writes there are refused outright instead of falling
	// through to the generic must-ask home prompt.
	ModeOffRefused
)

// ParseMode parses a memory setting value: on, read or off.
func ParseMode(s string) (Mode, error) {
	switch s {
	case "on":
		return ModeOn, nil
	case "read":
		return ModeRead, nil
	case "off":
		return ModeOff, nil
	}
	return ModeOn, fmt.Errorf("memory: %q is not one of on, read, off", s)
}

// Refused reports a mode under which memory writes are refused outright:
// off-refused (see ModeOffRefused) only.
func (m Mode) Refused() bool { return m == ModeOffRefused }

// ResolveMode merges the base (global+profile) and project (project+local)
// settings; project "" means unset. A project value can only narrow a base
// that is on: it never turns a base off or read back on.
func ResolveMode(base, project string) (mode Mode, hideProject bool) {
	switch base {
	case "off":
		return ModeOff, false
	case "read":
		return ModeRead, false
	}
	switch project {
	case "read":
		return ModeRead, false
	case "off":
		return ModeRead, true
	}
	return ModeOn, false
}

// Guard holds the write rules for the memory folders.
