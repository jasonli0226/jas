package providers

import (
	"encoding/json"
	"strings"
)

type oaiMessage struct {
	Role       string        `json:"role"`
	Content    *string       `json:"content,omitempty"`
	ToolCalls  []oaiToolCall `json:"tool_calls,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
}

type oaiToolCall struct {
	ID       string      `json:"id"`
	Type     string      `json:"type"`
	Function oaiFunction `json:"function"`
}

type oaiFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type oaiTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	} `json:"function"`
}

type oaiRequest struct {
	Model           string        `json:"model"`
	Messages        []oaiMessage  `json:"messages"`
	Tools           []oaiTool     `json:"tools,omitempty"`
	MaxTokens       int           `json:"max_tokens,omitempty"`
	ToolChoice      string        `json:"tool_choice,omitempty"`
	Reasoning       *oaiReasoning `json:"reasoning,omitempty"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
	Stream          bool          `json:"stream"`
	StreamOptions   struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

// oaiReasoning is OpenRouter's reasoning-effort control.
type oaiReasoning struct {
	Effort string `json:"effort"`
}

func strPtr(s string) *string { return &s }

// encodeRequest maps the neutral request to the wire format. openRouter says
// the endpoint takes OpenRouter's reasoning object instead of the standard
// reasoning_effort field.
func encodeRequest(req Request, openRouter bool) oaiRequest {
	r := oaiRequest{Model: req.Model, MaxTokens: req.MaxTokens, Stream: true}
	if len(req.Tools) > 0 {
		r.ToolChoice = req.ToolChoice
	}
	effort := req.ReasoningEffort
	if effort == "off" {
		effort = "none" // both OpenRouter and the standard field spell off as none
	}
	switch {
	case effort == "":
		// omitted: the model's own default
	case openRouter:
		r.Reasoning = &oaiReasoning{Effort: effort}
	default:
		r.ReasoningEffort = effort
	}
	r.StreamOptions.IncludeUsage = true
	if req.System != "" {
		r.Messages = append(r.Messages, oaiMessage{Role: "system", Content: strPtr(req.System)})
	}
	for _, m := range req.Messages {
		r.Messages = append(r.Messages, encodeMessage(m)...)
	}
	for _, t := range req.Tools {
		var ot oaiTool
		ot.Type = "function"
		ot.Function.Name, ot.Function.Description, ot.Function.Parameters = t.Name, t.Description, t.Schema
		r.Tools = append(r.Tools, ot)
	}
	return r
}

// encodeMessage maps one neutral message to one or more wire messages.
// Tool results become separate role "tool" messages, emitted first.
func encodeMessage(m Message) []oaiMessage {
	var text strings.Builder
	var calls []oaiToolCall
	var results []oaiMessage
	for _, b := range m.Content {
		switch b.Type {
		case BlockText:
			text.WriteString(b.Text)
		case BlockToolUse:
			// Arguments is a JSON string on the wire; pass the raw bytes so
			// invalid model-produced JSON can't break request encoding.
			calls = append(calls, oaiToolCall{ID: b.ToolUseID, Type: "function",
				Function: oaiFunction{Name: b.Name, Arguments: string(b.Input)}})
		case BlockToolResult:
			results = append(results, oaiMessage{Role: "tool", ToolCallID: b.ToolUseID, Content: strPtr(b.Text)})
		}
	}
	msgs := results
	if text.Len() > 0 || len(calls) > 0 {
		om := oaiMessage{Role: string(m.Role), ToolCalls: calls}
		if text.Len() > 0 {
			om.Content = strPtr(text.String())
		}
		msgs = append(msgs, om)
	}
	return msgs
}

// --- response parsing ---
