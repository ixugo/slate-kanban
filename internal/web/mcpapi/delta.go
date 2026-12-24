package mcpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/skills"
)

// Only fingerprints are retained. Every request reads authorized current data.
// A cursor identifies a specific snapshot, never the last request in flight.
type contextCursor struct {
	Delta  bool   `json:"delta,omitempty" jsonschema:"首次传 true 获取完整上下文及游标；丢失上下文时不传游标重新读取"`
	Cursor string `json:"context_cursor,omitempty" jsonschema:"同会话同对象上次完整应用的游标，返回差量；reset 时替换整个对象"`
}
type fingerprint [32]byte
type contextState struct {
	actor        kanban.Actor
	object       string
	hashes       map[string]fingerprint
	rows         map[string]map[int64]fingerprint
	commentCount int
}
type contextWindow struct {
	mu        sync.Mutex
	snapshots map[string]contextState
	order     []string
}

func (w *contextWindow) swap(cursor string, next contextState) (contextState, string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.snapshots == nil {
		w.snapshots = make(map[string]contextState)
	}
	prev, ok := w.snapshots[cursor]
	token := rand.Text()
	if len(w.order) >= 64 {
		delete(w.snapshots, w.order[0])
		w.order = w.order[1:]
	}
	w.snapshots[token] = next
	w.order = append(w.order, token)
	return prev, token, ok && prev.actor == next.actor && prev.object == next.object
}

// Static board collections can be large. Keep ordered IDs and replace only
// rows whose contents changed, including changes to an effective prompt.
func indexRows(raw json.RawMessage) (map[int64]fingerprint, []int64, []json.RawMessage, bool) {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || rows == nil {
		return nil, nil, nil, false
	}
	hashes := map[int64]fingerprint{}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		var entry struct {
			ID int64 `json:"id"`
		}
		if json.Unmarshal(row, &entry) != nil || entry.ID == 0 {
			return nil, nil, nil, false
		}
		if _, duplicate := hashes[entry.ID]; duplicate {
			return nil, nil, nil, false
		}
		ids = append(ids, entry.ID)
		hashes[entry.ID] = sha256.Sum256(row)
	}
	return hashes, ids, rows, true
}

var skillVersion = fmt.Sprintf("%x", sha256.Sum256([]byte(skills.SlateKanban())))

// The result is a shallow patch. Missing optional fields are explicitly cleared.
// Archive or deletion of an earlier comment invalidates the projected prefix.
func (a API) difference(actor kanban.Actor, object, cursor string, source any, live []string, comments []commentInfo) (map[string]any, error) {
	data, err := json.Marshal(source)
	if err != nil {
		return nil, err
	}
	fields := map[string]json.RawMessage{}
	if err = json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	next := contextState{actor: actor, object: object, hashes: map[string]fingerprint{}, commentCount: len(comments)}
	next.rows = map[string]map[int64]fingerprint{}
	for k, v := range fields {
		next.hashes[k] = sha256.Sum256(v)
		switch k {
		case "columns", "engineers":
			if hashes, _, _, valid := indexRows(v); valid {
				next.rows[k] = hashes
			}
		}
	}
	prev, token, ok := a.window.swap(cursor, next)
	out := map[string]any{"context_cursor": token}
	if !ok {
		out["reset"] = true
	}
	changed := !ok
	for k, v := range fields {
		same := ok && prev.hashes[k] == next.hashes[k]
		if same && !slices.Contains(live, k) {
			continue
		}
		if !same {
			changed = true
		}
		if ok && prev.rows[k] != nil && next.rows[k] != nil {
			_, ids, rows, _ := indexRows(v)
			upserts := []json.RawMessage{}
			for i, id := range ids {
				if prev.rows[k][id] != next.rows[k][id] {
					upserts = append(upserts, rows[i])
				}
			}
			out[k+"_patch"] = map[string]any{"ids": ids, "upsert": upserts}
			continue
		}
		if k == "comments" && ok {
			n := prev.commentCount
			if n <= len(comments) {
				prefix, err := json.Marshal(comments[:n])
				if err != nil {
					return nil, err
				}
				if sha256.Sum256(prefix) == prev.hashes[k] {
					out["comments_added"] = comments[n:]
					continue
				}
			}
			out["replace_comments"] = true
		}
		out[k] = v
	}
	if ok {
		for k := range prev.hashes {
			if _, exists := fields[k]; !exists {
				out[k] = nil
				changed = true
			}
		}
	}
	out["unchanged"] = !changed
	return out, nil
}

func (a API) cardResult(actor kanban.Actor, in contextCursor, c *kanban.CardDetail) (any, error) {
	if !in.Delta && in.Cursor == "" {
		return withNotice(c), nil
	}
	task := taskOf(c)
	out, err := a.difference(actor, fmt.Sprintf("card:%d:%d", c.BoardID, c.ID), in.Cursor, task, []string{"id", "key", "version", "column_id", "claim_active", "claimed_by", "claim_expires_at", "claim_engineer_id", "done", "pending_acceptance"}, task.Comments)
	if err == nil {
		addLease(out, c.ClaimExpiresAt)
		out["human_digest"] = kanban.HumanDigest(c.Comments)
		out["feedback_digest"] = kanban.DispatchFeedbackDigest(c.Comments, actor.Name)
	}
	return out, err
}
