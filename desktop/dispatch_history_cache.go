package desktop

import (
	"context"
	"slices"
	"sync"

	"slate-kanban/internal/core/kanban"
)

// History is reference material only. Never use the cached card for claims,
// instructions, approvals or writes. A published slice is immutable.
type historyIndex struct {
	mu     sync.Mutex
	boards map[int64]*kanban.BoardExport
}

func (d *dispatchRun) historySnapshot(ctx context.Context, job dispatchJob, id int64) (*kanban.BoardExport, error) {
	idx := d.history
	if idx == nil {
		return d.core.ExportBoard(ctx, job.actor(), id)
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if old := idx.boards[id]; old != nil {
		if next, ok := d.refreshHistory(ctx, old); ok {
			idx.boards[id] = next
			return next, nil
		}
	}
	full, err := d.core.ExportBoard(ctx, job.actor(), id)
	if err == nil {
		idx.boards[id] = full
	}
	return full, err
}
func (d *dispatchRun) refreshHistory(ctx context.Context, old *kanban.BoardExport) (*kanban.BoardExport, bool) {
	page, err := d.core.ListEvents(ctx, old.ID, old.Seq, 0)
	if err != nil || page.Truncated || page.HasMore || page.Latest < old.Seq {
		return nil, false
	}
	if page.Latest == old.Seq {
		return old, true
	}
	next := *old
	next.Cards = slices.Clone(old.Cards)
	seen := map[int64]bool{}
	for _, ev := range page.Events {
		if ev.CardID == 0 || ev.Type == kanban.EventCardDeleted || ev.Type == kanban.EventCardArchived {
			return nil, false
		}
		if seen[ev.CardID] {
			continue
		}
		seen[ev.CardID] = true
		card, err := d.core.GetCardDetail(ctx, ev.CardID)
		if err != nil || card.BoardID != old.ID || card.ArchivedAt != nil {
			return nil, false
		}
		entry := &kanban.ExportCard{CardView: card.CardView, Comments: card.Comments}
		i := slices.IndexFunc(next.Cards, func(c *kanban.ExportCard) bool { return c.ID == ev.CardID })
		if i < 0 {
			next.Cards = append(next.Cards, entry)
		} else {
			next.Cards[i] = entry
		}
		next.Seq = max(next.Seq, ev.ID)
	}
	return &next, next.Seq == page.Latest
}
