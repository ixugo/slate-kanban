package desktop

import (
	"bytes"
	"encoding/json"
	strictjson "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"slate-kanban/internal/core/kanban"
)

// Preparation is optional; only locally proven argument/contract mistakes may
// trigger another model turn. Core authorization, conflict and business errors
// are not formats, and a successful write must never be replayed.
type preparationContract struct {
	mu                         sync.Mutex
	deps, tags                 bool
	searched, declined, closed bool
	knownTags                  bool
	tagNames                   map[string]bool
	problems                   map[string]string
	terminal                   error
}

func (c *preparationContract) reject(tool, message string) error {
	c.problems[tool] = message
	return errors.New(message)
}

func (c *preparationContract) ready() error {
	if c.closed || c.declined {
		return errors.New("Preparation is already complete; do not call more tools")
	}
	if c.terminal != nil {
		return errors.New("Preparation stopped after a core operation failed; do not retry")
	}
	return nil
}

func (c *preparationContract) correction() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.terminal != nil {
		return "", c.terminal
	}
	if c.declined || (!c.deps && !c.tags) || len(c.problems) == 0 {
		return "", nil
	}
	var keys []string
	for k := range c.problems {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var problems []string
	for _, k := range keys {
		problems = append(problems, k+": "+c.problems[k])
	}
	return fmt.Sprintf("%s. Remaining missing fields: waits_on=%t, tags=%t. Search already completed=%t.", strings.Join(problems, "; "), c.deps, c.tags, c.searched), nil
}

func (c *preparationContract) keywords(words []string) error {
	if err := c.ready(); err != nil {
		return err
	}
	if !c.deps || c.searched {
		return c.reject("search_cards", "search_cards is allowed only once for missing waits_on; use the existing candidates or omit waits_on")
	}
	if len(words) < 1 || len(words) > 8 {
		return c.reject("search_cards", "keywords must contain 1–8 literal nonempty strings")
	}
	for _, word := range words {
		if v := strings.TrimSpace(word); v == "" || len(v) > 128 {
			return c.reject("search_cards", "each keyword must be nonempty and at most 128 UTF-8 bytes")
		}
	}
	return nil
}

func (c *preparationContract) patch(ids []int64, names []string, candidates map[int64]kanban.PreparationHit) error {
	if err := c.ready(); err != nil {
		return err
	}
	if len(ids)+len(names) == 0 {
		// Explicit no-match: success without writing or retrying.
		c.declined = true
		clear(c.problems)
		return nil
	}
	if len(ids) > 0 && !c.deps {
		return c.reject("update_card", "waits_on is already populated or not available; omit this field")
	}
	if len(names) > 0 && !c.tags {
		return c.reject("update_card", "tags is already populated or not available; omit this field")
	}
	seenIDs := map[int64]bool{}
	for _, id := range ids {
		if _, ok := candidates[id]; id <= 0 || !ok {
			return c.reject("update_card", "waits_on must contain positive integer IDs returned by the successful search_cards call")
		}
		seenIDs[id] = true
	}
	if len(seenIDs) > 20 {
		return c.reject("update_card", "waits_on allows at most 20 distinct candidate IDs")
	}
	seenNames := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || utf8.RuneCountInString(name) > 30 || strings.ContainsAny(name, "\r\n") {
			return c.reject("update_card", "tags must contain nonempty names (at most 30 characters, one line)")
		}
		key := strings.ToLower(name)
		if c.knownTags && !c.tagNames[key] {
			return c.reject("update_card", "tags must use existing names from the supplied tag list")
		}
		seenNames[key] = true
	}
	if len(seenNames) > 10 {
		return c.reject("update_card", "tags allows at most 10 distinct names")
	}
	return nil
}

// Reuse the SDK for protocol/discovery; preflight known tools/call arguments
// before the typed SDK callback, which otherwise cannot observe type/schema
// rejection. Do not echo arbitrary argument content or external errors.
func (c *preparationContract) handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "Invalid MCP request", http.StatusBadRequest)
			return
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		if json.Unmarshal(raw, &request) != nil || request.Method != "tools/call" || len(request.ID) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		problem := preparationArgumentProblem(request.Params.Name, request.Params.Arguments)
		if problem == "" && request.Params.Name == "search_cards" {
			c.mu.Lock()
			if !c.deps && !c.searched {
				problem = "search_cards is not available when waits_on is already populated; omit this tool"
			}
			c.mu.Unlock()
		}
		if problem == "" {
			next.ServeHTTP(w, r)
			return
		}
		c.mu.Lock()
		tool := request.Params.Name
		if tool != "search_cards" && tool != "update_card" {
			tool = "tools/call"
		}
		if err := c.ready(); err != nil {
			problem = err.Error()
		} else {
			_ = c.reject(tool, problem)
		}
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": request.ID,
			"result": map[string]any{"isError": true, "content": []map[string]string{{"type": "text", "text": problem}}},
		})
	})
}

func preparationArgumentProblem(tool string, raw json.RawMessage) string {
	if tool != "search_cards" && tool != "update_card" {
		return "Preparation only supports search_cards and update_card"
	}
	if len(raw) == 0 && tool == "update_card" {
		return ""
	}
	var fields map[string]json.RawMessage
	if strictjson.Unmarshal(raw, &fields) != nil || fields == nil {
		return "arguments must be a JSON object"
	}
	for name, value := range fields {
		switch {
		case tool == "search_cards" && name == "keywords", tool == "update_card" && name == "tags":
			var list []string
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &list) != nil {
				return name + " must be a JSON array of strings"
			}
			// encoding/json allows null a string's zero value; callback
			// rejects blank keywords/tags rather than silently accepting it.
		case tool == "update_card" && name == "waits_on":
			var list []int64
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &list) != nil {
				return "waits_on must be a JSON array of integer candidate IDs"
			}
		default:
			return "unexpected argument field; only keywords for search_cards, or waits_on/tags for update_card are allowed"
		}
	}
	if tool == "search_cards" && fields["keywords"] == nil {
		return "search_cards requires keywords: a JSON array of strings"
	}
	return ""
}
