package desktop

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

const chatGuidanceMarker = "\n\nUser guidance for this turn (takes precedence):\n"

// A steer can only interrupt the exact turn that issued its key. Under b.mu,
// taking the pending messages and sealing a completed attempt are atomic.
type chatSteering struct {
	key       string
	remaining int
	cancel    context.CancelFunc
	pending   []string
}

func (b *chatBridge) steer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key  string `json:"turn_id"`
		Text string `json:"text"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req) != nil || req.Key == "" || strings.TrimSpace(req.Text) == "" {
		http.Error(w, "Invalid guidance", 400)
		return
	}
	b.mu.Lock()
	s := b.steering
	if s == nil || s.key != req.Key {
		b.mu.Unlock()
		http.Error(w, "Turn is no longer accepting guidance", 409)
		return
	}
	const separator = chatGuidanceMarker
	if len(req.Text)+len(separator) > s.remaining {
		b.mu.Unlock()
		http.Error(w, "Guidance exceeds the remaining chat context", 413)
		return
	}
	s.remaining -= len(req.Text) + len(separator)
	s.pending = append(s.pending, separator+req.Text)
	if s.cancel != nil {
		s.cancel()
	}
	b.mu.Unlock()
	writeDispatchJSON(w, true)
}
