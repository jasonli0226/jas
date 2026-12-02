package core

// TaskStarted is the task_started payload: a background task began. The id
// field is task_id because id is the event header's own field.
type TaskStarted struct {
	ID    int    `json:"task_id"`
	Kind  string `json:"kind"`  // "shell" | "research"
	Label string `json:"label"` // the command
	By    string `json:"by"`    // "agent" | "owner"
	Log   string `json:"log"`   // log file path
}

// TaskFinished is the task_finished payload: a background task ended.
type TaskFinished struct {
	ID         int    `json:"task_id"`
	Kind       string `json:"kind"`
	State      string `json:"state"` // done | failed | stopped | timed_out
	ExitCode   *int   `json:"exit_code,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Reason     string `json:"reason,omitempty"`     // why a researcher failed: its session's free-text stop reason, e.g. "tokens"
	InTokens   int    `json:"in_tokens,omitempty"`  // a researcher's prompt tokens
	OutTokens  int    `json:"out_tokens,omitempty"` // a researcher's completion tokens
	Result     string `json:"result"`               // the text Deliver hands to the agent
}

// TaskDelivered is the task_delivered payload: a finished task's result
// reached the agent.
type TaskDelivered struct {
	ID  int    `json:"task_id"`
	Via string `json:"via"` // "inject" | "message"
}

// PendingTask is a finished task whose result was never delivered to the
// agent (ReplayState.PendingTasks).
type PendingTask struct {
	ID   int
	Text string
}
