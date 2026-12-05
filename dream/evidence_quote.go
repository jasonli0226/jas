package dream

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// quote redacts s, trims it to ItemTrim bytes with a marker, and quotes it so
// quoted text cannot pass for digest structure.
func (d *digester) quote(sd *sessionDigest, s string, tail bool) string {
	if sd == nil {
		sd = &sessionDigest{} // header-level strings are not counted
	}
	s = d.redact(s)
	marker := ""
	if len(s) > ItemTrim {
		cut := len(s) - ItemTrim
		if tail {
			i := len(s) - ItemTrim
			for i < len(s) && !utf8.RuneStart(s[i]) {
				i++
			}
			cut = i
			s = s[i:]
		} else {
			i := ItemTrim
			for i > 0 && !utf8.RuneStart(s[i]) {
				i--
			}
			cut = len(s) - i
			s = s[:i]
		}
		marker = fmt.Sprintf(" [trimmed: %d bytes cut]", cut)
		sd.trim++
	}
	return strconv.Quote(s) + marker
}

// safeID redacts a session id and flattens control characters so it is safe
// in a heading or citation.
func (d *digester) safeID(id string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, d.redact(id))
}
