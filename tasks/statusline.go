package tasks

import (
	"fmt"
	"strings"
	"time"
)

// StatusLine is a task as one line, shared by task_status and /tasks.
func StatusLine(t Task) string {
	state := strings.ReplaceAll(string(t.State), "_", " ")
	if t.State == StateFailed && t.ExitCode != nil {
		state += fmt.Sprintf(" exit %d", *t.ExitCode)
	}
	dur := ""
	if !t.Started.IsZero() {
		// Pre-resume tasks have no times: no duration, not an absurd one.
		end := t.Ended
		if end.IsZero() {
			end = time.Now()
		}
		dur = " " + end.Sub(t.Started).Round(time.Second).String()
	}
	return fmt.Sprintf("#%d %s %s%s  %s", t.ID, t.Kind, state, dur, t.Label)
}
