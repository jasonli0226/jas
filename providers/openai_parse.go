package providers

import (
	"encoding/json"
	"fmt"
)

type oaiChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		Details          struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

// parseChunk converts one OpenAI chat-completions chunk into StreamEvents.
func parseChunk(payload []byte) ([]StreamEvent, error) {
	var c oaiChunk
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, fmt.Errorf("parse chunk: %w", err)
	}
	var evs []StreamEvent
	for _, ch := range c.Choices {
		if r := firstNonEmpty(ch.Delta.Reasoning, ch.Delta.ReasoningContent); r != "" {
			evs = append(evs, StreamEvent{Reasoning: r})
		}
		if ch.Delta.Content != "" {
			evs = append(evs, StreamEvent{Text: ch.Delta.Content})
		}
		for _, tc := range ch.Delta.ToolCalls {
			evs = append(evs, StreamEvent{ToolCallDelta: &ToolCallDelta{
				Index: tc.Index, ID: tc.ID, Name: tc.Function.Name, ArgsFragment: tc.Function.Arguments,
			}})
		}
		if ch.FinishReason != "" {
			evs = append(evs, StreamEvent{FinishReason: ch.FinishReason})
		}
	}
	if c.Usage != nil {
		evs = append(evs, StreamEvent{Usage: &Usage{
			PromptTokens: c.Usage.PromptTokens, CompletionTokens: c.Usage.CompletionTokens,
			CachedTokens: c.Usage.Details.CachedTokens,
		}})
	}
	return evs, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
