package kanbanapi_test

import (
	"net/http"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

func TestCardDetailEngineerLeaseUsage(t *testing.T) {
	s := newStack(t)
	b := s.newBoard(t, "LEASE")
	card := s.newCard(t, b, b.pickup(t).ID, "lease")
	now := time.Now().Add(-2 * time.Minute).Truncate(time.Millisecond)
	core := kanban.NewCore(s.db, kanban.WithClock(func() time.Time { return now }))
	ctx := t.Context()
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "test"}
	team, err := s.db.Engineer().ListByBoard(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	var dev *kanban.Engineer
	for _, e := range team {
		if e.Kind != kanban.EngineerReview {
			dev = e
			break
		}
	}
	if dev == nil {
		t.Fatal("missing engineer")
	}
	if _, err = core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: dev.ID}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if _, err = core.ReleaseCard(ctx, actor, card.ID); err != nil {
		t.Fatal(err)
	}
	path := "/cards/" + id(card.ID)
	detail := decode[struct {
		Usage kanban.CardLeaseUsage `json:"engineer_lease_usage"`
	}](t, s.human(t, http.MethodGet, path, nil))
	rows := detail.Usage.Engineers
	if detail.Usage.Partial || len(rows) != 1 || rows[0].EngineerID != dev.ID || rows[0].Name != dev.Name || rows[0].Seconds != 60 || rows[0].Active {
		t.Fatalf("wrong lease detail: %+v", detail.Usage)
	}
}
