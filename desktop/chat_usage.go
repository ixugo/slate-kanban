package desktop

import (
	"encoding/json"
	"strings"
)

type chatUsage struct {
	Used  int64 `json:"used"`
	Limit int64 `json:"limit,omitempty"`
}

func tokenValue(row map[string]any, key string) int64 {
	n, _ := row[key].(float64)
	if n <= 0 || n > 1e12 {
		return 0
	}
	return int64(n)
}

func tokensFromUsage(usage map[string]any) int64 {
	for _, key := range []string{"total_tokens", "totalTokens"} {
		if total := tokenValue(usage, key); total > 0 {
			return total
		}
	}
	return tokenValue(usage, "input_tokens") + tokenValue(usage, "output_tokens") +
		tokenValue(usage, "cache_creation_input_tokens") + tokenValue(usage, "cache_read_input_tokens") +
		tokenValue(usage, "input") + tokenValue(usage, "output") + tokenValue(usage, "cacheRead") + tokenValue(usage, "cacheWrite")
}

func chatReplyUsage(host string, raw []byte) *chatUsage {
	if host == "claude" {
		var row map[string]any
		if json.Unmarshal(claudeResult(raw), &row) == nil {
			if tokens := tokensFromUsage(mapValue(row, "usage")); tokens > 0 {
				return &chatUsage{Used: tokens}
			}
		}
		return nil
	}
	var latest *chatUsage
	for _, line := range strings.Split(string(raw), "\n") {
		var row map[string]any
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		var usage map[string]any
		switch {
		case stringValue(row, "type") == "turn.completed":
			usage = mapValue(row, "usage")
		case stringValue(row, "type") == "message_end":
			message := mapValue(row, "message")
			if stringValue(message, "role") == "assistant" {
				usage = mapValue(message, "usage")
			}
		}
		if tokens := tokensFromUsage(usage); tokens > 0 {
			latest = &chatUsage{Used: tokens}
		}
	}
	return latest
}

func chatHistoryUsage(host string, row map[string]any) *chatUsage {
	if host == "codex" {
		payload := mapValue(row, "payload")
		if stringValue(payload, "type") != "token_count" {
			return nil
		}
		info := mapValue(payload, "info")
		if tokens := tokensFromUsage(mapValue(info, "last_token_usage")); tokens > 0 {
			return &chatUsage{Used: tokens, Limit: tokenValue(info, "model_context_window")}
		}
		return nil
	}
	message := mapValue(row, "message")
	if stringValue(message, "role") == "assistant" {
		if tokens := tokensFromUsage(mapValue(message, "usage")); tokens > 0 {
			return &chatUsage{Used: tokens}
		}
	}
	return nil
}
