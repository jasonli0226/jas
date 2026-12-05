package tasks

import (
	"github.com/jasonli0226/jas-agent/core"
	"strings"
)

// Deliver takes every held result, joined by a blank line, and logs
// task_delivered with via for each; "" and nil when nothing is held. Each
// result goes out once, to whichever caller takes it first.
func (m *Manager) Deliver(via string) (text string, ids []int) {
	return m.deliver(nil, via)
}

// DeliverIDs takes only the held results named in ids (each once, in held
// order), logging task_delivered with via for each; "" and nil when none of
// them is held. The caller runs this on its own goroutine, never inside the
// chat's Update: it logs.
func (m *Manager) DeliverIDs(ids []int, via string) (text string, delivered []int) {
	if len(ids) == 0 {
		return "", nil
	}
	return m.deliver(ids, via)
}

// Held returns a snapshot of the finished results not yet delivered.
func (m *Manager) Held() []core.PendingTask {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]core.PendingTask(nil), m.held...)
}

// deliver takes the held results whose id is in ids (nil: all), logs
// task_delivered with via for each one taken, and returns their texts
// joined by a blank line and their ids in held order.
func (m *Manager) deliver(ids []int, via string) (text string, delivered []int) {
	want := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		want[id] = struct{}{}
	}
	m.mu.Lock()
	var taken []core.PendingTask
	if len(want) == 0 {
		taken, m.held = m.held, nil
	} else {
		kept := m.held[:0]
		for _, h := range m.held {
			if _, ok := want[h.ID]; ok {
				taken = append(taken, h)
				continue
			}
			kept = append(kept, h)
		}
		m.held = kept
	}
	m.mu.Unlock()
	if len(taken) == 0 {
		return "", nil
	}
	texts := make([]string, len(taken))
	for i, h := range taken {
		texts[i], delivered = h.Text, append(delivered, h.ID)
		// Best effort: the result has already left the held list.
		_ = m.log.Append(core.EvTaskDelivered, core.TaskDelivered{ID: h.ID, Via: via})
	}
	return strings.Join(texts, "\n\n"), delivered
}
