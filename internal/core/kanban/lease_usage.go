package kanban

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"slices"
	"time"
)

// leaseUsageState is a compact durable per-card ledger, separate from the prunable activity log.
// Current lease expiry remains authoritative on Card; renewal never adds time twice.
type leaseUsageState struct {
	Totals      map[int64]int64  `json:"totals_ms,omitempty"`
	Names       map[int64]string `json:"names,omitempty"`
	StartedAtMS int64            `json:"started_at_ms,omitzero"`
	Partial     bool             `json:"partial,omitzero"`
}

func (s *leaseUsageState) add(id int64, start, end time.Time) {
	if id <= 0 || start.IsZero() || end.Before(start) {
		return
	}
	if s.Totals == nil {
		s.Totals = make(map[int64]int64)
	}
	s.Totals[id] += end.Sub(start).Milliseconds()
}

func (s *leaseUsageState) rememberName(id int64, name string) {
	if id <= 0 || name == "" {
		return
	}
	if s.Names == nil {
		s.Names = make(map[int64]string)
	}
	s.Names[id] = name
}

func (s *leaseUsageState) close(card *Card, now time.Time) {
	if card.ClaimEngineerID > 0 && s.StartedAtMS != 0 && card.ClaimExpiresAt != nil {
		s.add(card.ClaimEngineerID, time.UnixMilli(s.StartedAtMS), minTime(now, *card.ClaimExpiresAt))
	}
	s.StartedAtMS = 0
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// Old releases did not persist the final renewed expiry. Only use documented boundaries;
// missing events and ambiguous renewals are explicitly marked as partial estimates.
func loadLeaseUsage(ctx context.Context, events EventStorer, card *Card) (*leaseUsageState, error) {
	if card.LeaseUsage != nil {
		return card.LeaseUsage, nil
	}
	history, err := events.ListBefore(ctx, card.BoardID, 0, ActivityFilter{CardID: card.ID, Types: []string{EventCardCreated, EventCardClaimed, EventCardReleased, EventCardMoved}}, -1)
	if err != nil {
		return nil, wrapDB("读取领取历史", err)
	}
	s := &leaseUsageState{}
	seenCreate := false
	type observedLease struct {
		id            int64
		agent         string
		start, expiry time.Time
		lastMove      time.Time
	}
	var open *observedLease
	// Some legacy FinishCard transitions cleared the lease without a release
	// event. A move alone is not a release (desktop may keep its claim).
	// Only after a different/new owner or the persisted unclaimed state
	// establishes the previous lease ended, use its last observed holder
	// move as a bounded, explicitly partial estimate.
	closeLegacyMove := func() {
		if open != nil && !open.lastMove.IsZero() {
			s.add(open.id, open.start, minTime(open.lastMove, open.expiry))
			s.Partial = true
		}
	}
	for _, event := range slices.Backward(history) {
		var payload struct {
			EngineerID   int64     `json:"engineer_id"`
			Agent        string    `json:"agent"`
			EngineerName string    `json:"engineer_name"`
			ExpiresAt    time.Time `json:"expires_at"`
			ExpiredAt    time.Time `json:"expired_at"`
		}
		if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
			open = nil
			continue
		}
		switch event.Type {
		case EventCardCreated:
			seenCreate = true
		case EventCardClaimed:
			s.Partial = true
			s.rememberName(payload.EngineerID, payload.EngineerName)
			if payload.ExpiresAt.Before(event.CreatedAt) || payload.Agent == "" {
				open = nil
				continue
			}
			// Older versions sometimes logged repeated renewals. Preserve a continuous observed lease.
			if open != nil && open.id == payload.EngineerID && open.agent == payload.Agent && !event.CreatedAt.After(open.expiry) {
				open.expiry = payload.ExpiresAt
				continue
			}
			// No release/expiry evidence for a previous lease: do not fabricate its end.
			closeLegacyMove()
			open = &observedLease{id: payload.EngineerID, agent: payload.Agent, start: event.CreatedAt, expiry: payload.ExpiresAt}
		case EventCardMoved:
			if open != nil && event.ActorKind == string(ActorAgent) && event.Actor == open.agent && !event.CreatedAt.Before(open.start) {
				open.lastMove = event.CreatedAt
			}
		case EventCardReleased:
			s.Partial = true
			if open != nil && open.agent == payload.Agent {
				end := minTime(event.CreatedAt, open.expiry)
				if !payload.ExpiredAt.IsZero() && !payload.ExpiredAt.After(event.CreatedAt) {
					end = payload.ExpiredAt
				}
				s.add(open.id, open.start, end)
			}
			open = nil
		}
	}
	s.Partial = s.Partial || !seenCreate || card.ClaimedBy != ""
	if open != nil && open.id == card.ClaimEngineerID && open.agent == card.ClaimedBy && card.ClaimExpiresAt != nil {
		s.StartedAtMS = open.start.UnixMilli()
	} else {
		closeLegacyMove()
	}
	return s, nil
}

// ensureLeaseUsage snapshots recoverable legacy history before the first mutation so
// future activity log pruning cannot discard already measured time.
func (u *unit) ensureLeaseUsage(ctx context.Context, card *Card) error {
	s, err := loadLeaseUsage(ctx, u.event, card)
	if err != nil {
		return err
	}
	card.LeaseUsage = s
	// A legacy active lease with a missing claim event can be measured from
	// the first observed mutation, but not retroactively.
	if s.StartedAtMS == 0 && claimActive(card, u.now()) && card.ClaimEngineerID > 0 {
		s.Partial = true
		s.StartedAtMS = u.now().UnixMilli()
	}
	return nil
}

// RestoreLegacyLeaseUsage captures surviving historical activity before it is pruned.
// Called only by startup migration; it prepares the field, leaving storage to the caller.
func (c Core) RestoreLegacyLeaseUsage(ctx context.Context, card *Card) error {
	if card.LeaseUsage != nil {
		return nil
	}
	state, err := loadLeaseUsage(ctx, c.store.Event(), card)
	if err != nil {
		return err
	}
	if len(state.Totals) > 0 || card.ClaimEngineerID > 0 {
		team, err := c.store.Engineer().ListByBoard(ctx, card.BoardID)
		if err != nil {
			return wrapDB("读取工程师", err)
		}
		for _, e := range team {
			if _, ok := state.Totals[e.ID]; (ok || e.ID == card.ClaimEngineerID) && state.Names[e.ID] == "" {
				state.rememberName(e.ID, e.Name)
			}
		}
	}
	if state.StartedAtMS == 0 && card.ClaimEngineerID > 0 && claimActive(card, c.now()) {
		state.Partial = true
		state.StartedAtMS = c.now().UnixMilli()
	}
	card.LeaseUsage = state
	return nil
}

type EngineerLeaseTime struct {
	EngineerID int64  `json:"engineer_id"`
	Name       string `json:"name"`
	Seconds    int64  `json:"seconds"`
	Active     bool   `json:"active"`
}

type CardLeaseUsage struct {
	Engineers []EngineerLeaseTime `json:"engineers"`
	Partial   bool                `json:"partial"`
}

// CardEngineerLeaseUsage is read-only, for the detail UI, not every agent handoff.
func (c Core) CardEngineerLeaseUsage(ctx context.Context, card *Card) (*CardLeaseUsage, error) {
	state, err := loadLeaseUsage(ctx, c.store.Event(), card)
	if err != nil {
		return nil, err
	}
	rows := make(map[int64]EngineerLeaseTime, len(state.Totals))
	for id, ms := range state.Totals {
		rows[id] = EngineerLeaseTime{EngineerID: id, Seconds: ms / 1000}
	}
	now := c.now()
	if state.StartedAtMS != 0 && card.ClaimEngineerID > 0 && card.ClaimExpiresAt != nil {
		id := card.ClaimEngineerID
		row := rows[id]
		row.EngineerID = id
		elapsed := max(0, minTime(now, *card.ClaimExpiresAt).Sub(time.UnixMilli(state.StartedAtMS)).Milliseconds())
		row.Seconds = (state.Totals[id] + elapsed) / 1000
		row.Active = claimActive(card, now)
		rows[id] = row
	}
	if p := card.PeerLane; p != nil && p.Owner != "" && p.StartedAtMS != 0 && p.LeaseUntilMS != 0 {
		id := p.Origin.participant(p.Phase).SeatID
		row := rows[id]
		row.EngineerID = id
		elapsed := max(0, minTime(now, time.UnixMilli(p.LeaseUntilMS)).Sub(time.UnixMilli(p.StartedAtMS)).Milliseconds())
		row.Seconds = (state.Totals[id] + elapsed) / 1000
		row.Active = p.LeaseUntilMS > now.UnixMilli()
		rows[id] = row
	}
	result := &CardLeaseUsage{Engineers: make([]EngineerLeaseTime, 0, len(rows)), Partial: state.Partial}
	if len(rows) > 0 {
		// ClaimEngineerID identifies a project team slot, not the global role ID.
		team, err := c.store.Engineer().ListByBoard(ctx, card.BoardID)
		if err != nil {
			return nil, wrapDB("读取工程师", err)
		}
		names := make(map[int64]string, len(team))
		for _, member := range team {
			names[member.ID] = member.Name
		}
		for _, row := range rows {
			row.Name = cmp.Or(names[row.EngineerID], state.Names[row.EngineerID])
			result.Engineers = append(result.Engineers, row)
		}
	}
	slices.SortFunc(result.Engineers, func(a, b EngineerLeaseTime) int {
		return cmp.Compare(a.EngineerID, b.EngineerID)
	})
	return result, nil
}
