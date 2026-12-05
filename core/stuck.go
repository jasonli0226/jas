package core

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"

	"github.com/jasonli0226/jas-agent/providers"
)

// Loop stop (#333, #340): a model that repeats a call with the same result,
// or keeps hitting denials (policy refusals, or the user's "no"), gets one note in the tool results; if it
// carries on, the user message ends as stuck.

// Thresholds per user message.
const (
	stuckRepeatNote = 3 // same call, same result: note
	stuckRepeatStop = 5 // ... stop
	stuckDenyNote   = 3 // denied results in a row: note
	stuckDenyStop   = 6 // ... stop
)

// Verdict kinds (the loop_note event's kind).
const (
	stuckKindRepeat = "repeat"
	stuckKindDenied = "denied"
)

// StuckPrefix starts every reason the loop stop ends a message with.
const StuckPrefix = "stuck: "

// stuckDenyKey is the denial streak's entry in stuckDetector.notedAt.
const stuckDenyKey = "\x00denied"

var digitsRe = regexp.MustCompile(`[0-9]+`)

// stuckVerdict is what one tool batch adds: a note for the model (Kind and
// Count describe it), and/or the reason to stop ("" = carry on).
type stuckVerdict struct {
	Note  string
	Kind  string
	Count int
	Stop  string
}

// stuckDetector counts, over one user message, identical calls with the same
// normalized result and consecutive denials. A stop needs a note delivered in
// an earlier batch, so the model is always warned once first.
type stuckDetector struct {
	batches int
	counts  map[string]int    // repeat key → calls seen
	lastKey map[string]string // call key → its latest repeat key
	notedAt map[string]int    // repeat key or stuckDenyKey → batch of its note
	streak  int               // consecutive denied results
	edits   int               // successful write and edit calls so far
}

// observe feeds one batch: calls and their results and statuses, in call
// order.
func (d *stuckDetector) observe(calls, results []providers.ContentBlock, statuses []string) stuckVerdict {
	if d.counts == nil {
		d.counts, d.lastKey, d.notedAt = map[string]int{}, map[string]string{}, map[string]int{}
	}
	d.batches++
	var v stuckVerdict
	for i, r := range results {
		var call providers.ContentBlock
		if i < len(calls) {
			call = calls[i]
		}
		if statuses[i] == statusDenied {
			d.streak++
			d.hit(&v, stuckDenyKey, d.streak, stuckDenyNote, stuckDenyStop,
				func() string {
					return fmt.Sprintf("[jas] %d calls in a row were denied. Retrying will not change that; change approach, or stop and report what you could not do.", d.streak)
				},
				func() string { return fmt.Sprintf(StuckPrefix+"%d denied calls in a row", d.streak) },
				stuckKindDenied)
			continue
		}
		d.streak = 0
		delete(d.notedAt, stuckDenyKey)
		ok := statuses[i] == statusOK
		key := d.repeatKey(call, r.Text, ok)
		if ok && (call.Name == "write" || call.Name == "edit") {
			d.edits++
		}
		d.counts[key]++
		n := d.counts[key]
		desc := describeCall(call)
		d.hit(&v, key, n, stuckRepeatNote, stuckRepeatStop,
			func() string {
				return fmt.Sprintf("[jas] You have made the same call %d times with the same result: %s. Repeating it will not change the outcome; change approach, or stop and report what is blocking you.", n, desc)
			},
			func() string { return fmt.Sprintf(StuckPrefix+"%s repeated %d times with the same result", desc, n) },
			stuckKindRepeat)
	}
	return v
}

// hit applies one counter's thresholds to v: the first note of the batch,
// and a stop once the counter's note went out in an earlier batch.
func (d *stuckDetector) hit(v *stuckVerdict, key string, n, noteAt, stopAt int, note, stop func() string, kind string) {
	at, noted := d.notedAt[key]
	if n >= stopAt && noted && at < d.batches && v.Stop == "" {
		v.Stop = stop()
		return
	}
	if n >= noteAt && !noted {
		d.notedAt[key] = d.batches
		if v.Note == "" {
			v.Note, v.Kind, v.Count = note(), kind, n
		}
	}
}

// repeatKey is the call plus a hash of its result with digit runs folded
// (timings, counts). An ok result also carries the edit count, so the same
// passing test or clean status after each edit is progress, while the same
// failure after an edit still repeats. A read answered with a dedup note
// keeps the key of the read it stands for.
func (d *stuckDetector) repeatKey(call providers.ContentBlock, text string, ok bool) string {
	ck := call.Name + "\x00" + compactJSON(call.Input)
	if ok {
		ck += fmt.Sprintf("\x00%d", d.edits)
	}
	if strings.HasPrefix(text, readUnchangedPrefix) {
		if k, ok := d.lastKey[ck]; ok {
			return k
		}
	}
	sum := sha256.Sum256([]byte(digitsRe.ReplaceAllString(text, "N")))
	k := ck + "\x00" + string(sum[:])
	d.lastKey[ck] = k
	return k
}

// describeCall names a call for a note or reason: the tool and its first
// path, command or pattern argument, clipped.
func describeCall(call providers.ContentBlock) string {
	name := call.Name
	if name == "" {
		name = unknownToolTag
	}
	if arg := callArg(call.Input); arg != "" {
		return fmt.Sprintf("%s %q", name, arg)
	}
	return name
}
