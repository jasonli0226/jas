package dream

import (
	"fmt"
	"sort"
	"strings"
)

func render(sess []*sessionDigest, st EvidenceStats, notices []string, moreNotices, capBytes int, d *digester, out *EvidenceStats) string {
	var b strings.Builder
	reads := map[string]int{}
	for _, s := range sess {
		st.Items += len(s.items)
		st.TrimmedStrings += s.trim
		for p, n := range s.reads {
			reads[p] += n
		}
	}
	st.Items += len(reads)
	*out = st
	b.WriteString("# Evidence digest\n\n")
	b.WriteString(quotedDataWarning + "\n\n")
	if len(sess) > 0 {
		newest, oldest := sess[0].ref, sess[len(sess)-1].ref
		fmt.Fprintf(&b, "- Window: %s to %s\n", refDate(oldest), refDate(newest))
	}
	fmt.Fprintf(&b, "- Sessions: %d included, %d dropped by the %d KB cap\n", st.Sessions, st.DroppedSessions, capBytes>>10)
	fmt.Fprintf(&b, "- Items: %d included, %d dropped by the cap; %d quoted strings trimmed to %d KB\n", st.Items, st.DroppedItems, st.TrimmedStrings, ItemTrim>>10)
	for _, n := range notices {
		fmt.Fprintf(&b, "- Notice: %s\n", d.quote(nil, n, false))
	}
	if moreNotices > 0 {
		fmt.Fprintf(&b, "- \u2026 %d more notices\n", moreNotices)
	}
	b.WriteString("- Each item cites `<session-id>#<seq>`; read that event in the session log for the full text.\n\n")
	if len(reads) > 0 {
		b.WriteString("## Memory reads\n\n")
		paths := make([]string, 0, len(reads))
		for p := range reads {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			fmt.Fprintf(&b, "- %s read %d times\n", d.quote(nil, p, false), reads[p])
		}
		b.WriteString("\n")
	}
	for _, s := range sess {
		fmt.Fprintf(&b, "## %s \u2014 %s \u2014 %s\n\n", d.safeID(s.ref.SessionID), d.quote(nil, s.ref.Root, false), refDate(s.ref))
		for _, it := range s.items {
			b.WriteString("- " + it + "\n")
		}
		if len(s.items) == 0 {
			b.WriteString("(nothing to report)\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}
