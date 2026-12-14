package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type chatFailure struct {
	Detail string `json:"detail"`
	Hint   string `json:"hint"`
}

func (e *chatFailure) Error() string { return e.Detail }

var (
	chatANSI       = regexp.MustCompile("\\x1b\\[[0-9;?]*[ -/]*[@-~]")
	chatCredential = regexp.MustCompile(`(?i)(?:bearer\s+|(?:authorization|api[_-]?key|access[_-]?token|refresh[_-]?token|token|password|secret)["']?\s*[:=]\s*["']?(?:bearer\s+)?)[^\s"',}]+|\b(?:sk-|ghp_|github_pat_)[a-zA-Z0-9_*-]+`)
	chatURL        = regexp.MustCompile(`https?://[^\s"']+`)
)

func safeChatDetail(s, prompt string) string {
	if prompt != "" {
		s = strings.ReplaceAll(s, prompt, "[prompt]")
	}
	s = chatANSI.ReplaceAllString(s, "")
	s = chatURL.ReplaceAllString(s, "[URL]")
	s = chatCredential.ReplaceAllString(s, "[redacted]")
	return clipChatText(strings.Join(strings.Fields(s), " "), 600)
}

// Codex emits the provider's error in stdout, sometimes encoded as JSON
// inside another JSON string. A warning on stderr is not the turn result.
func chatDiagnostic(raw, stderr string) (detail, fallback string) {
	var failed bool
	safeToRetry := len(raw) < 1<<20
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if json.Unmarshal([]byte(line), &event) != nil {
			safeToRetry = false
			continue
		}
		switch stringValue(event, "type") {
		case "thread.started", "turn.started":
		case "item.completed":
			item := mapValue(event, "item")
			if stringValue(item, "type") != "error" {
				safeToRetry = false
			} else if detail == "" {
				detail = stringValue(item, "message")
			}
		case "turn.failed":
			failed = true
			detail = stringValue(mapValue(event, "error"), "message")
			if detail == "" {
				detail = stringValue(event, "error")
			}
		case "error":
			if !failed {
				detail = stringValue(event, "message")
			}
		default:
			safeToRetry = false
			if event["is_error"] == true {
				detail = stringValue(event, "result")
			}
			if msg := stringValue(mapValue(event, "message"), "errorMessage"); msg != "" {
				detail = msg
			}
		}
	}
	var provider struct {
		Error struct{ Message, Param, Code string }
	}
	if json.Unmarshal([]byte(detail), &provider) == nil && provider.Error.Message != "" {
		e := provider.Error
		detail = e.Message
		// Only a rejected request with no tool activity is safe to resubmit.
		if failed && safeToRetry && e.Param == "reasoning.effort" && e.Code == "unsupported_value" {
			_, choices, ok := strings.Cut(strings.ToLower(detail), "supported values")
			if ok {
				for _, level := range []string{"medium", "low", "high", "minimal", "none"} {
					if strings.Contains(choices, "'"+level+"'") || strings.Contains(choices, "\""+level+"\"") {
						fallback = level
						break
					}
				}
			}
		}
	}
	if strings.TrimSpace(detail) == "" {
		for _, line := range strings.Split(stderr, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "{") || strings.HasPrefix(line, "Usage:") {
				continue
			}
			if detail == "" || strings.Contains(strings.ToLower(line), "error") {
				detail = line
			}
		}
	}
	return detail, fallback
}

func chatRunError(ctx context.Context, input chatTurn, cause error, detail string) error {
	if ctx.Err() != nil {
		cause = ctx.Err()
		detail = ""
	}
	message := strings.ToLower(detail + " " + cause.Error())
	hint := "cli"
	switch {
	case strings.Contains(message, "401"), strings.Contains(message, "unauthorized"), strings.Contains(message, "api key"), strings.Contains(message, "login"), strings.Contains(message, "not logged in"):
		hint = "auth"
	case providerBackoff(message), strings.Contains(message, "429"):
		hint = "quota"
	case strings.Contains(message, "effort"), strings.Contains(message, "model") && strings.Contains(message, "support"):
		hint = "model"
	case hostConnectivityFailure(message), strings.Contains(message, "connect"), strings.Contains(message, "timed out"), strings.Contains(message, "deadline exceeded"), strings.Contains(message, "stream disconnected"):
		hint = "network"
	}
	text := fmt.Sprintf("%s · %s (%v)", dispatchHostSpec(input.Profile.Host).name, input.Profile.Model, cause)
	if reason := safeChatDetail(detail, input.Prompt); reason != "" {
		text += " — " + reason
	}
	return &chatFailure{Detail: text, Hint: hint}
}
