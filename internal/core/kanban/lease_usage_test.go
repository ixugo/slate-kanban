package kanban_test

import (
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

func TestCardEngineerLeaseUsage(t *testing.T) {
	now := claimNow
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	ctx := t.Context()
	dev, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colDoing, "tracked")
	claim := func(actor kanban.Actor, id int64, minutes int) {
		t.Helper()
		if _, err := e.core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: id, LeaseMinutes: minutes}); err != nil {
			t.Fatal(err)
		}
	}
	usage := func(wantDev, wantReview int64, active bool) {
		t.Helper()
		d, err := e.core.GetCardDetail(ctx, card.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.core.CardEngineerLeaseUsage(ctx, d.Card)
		if err != nil {
			t.Fatal(err)
		}
		if got.Partial {
			t.Fatalf("new history unexpectedly partial: %+v", got)
		}
		times := map[int64]int64{}
		running := false
		for _, row := range got.Engineers {
			times[row.EngineerID] = row.Seconds
			if row.EngineerID == dev.ID && row.Name != dev.Name {
				t.Fatalf("wrong team-slot name: %+v", row)
			}
			running = running || row.Active
		}
		if times[dev.ID] != wantDev || times[reviewer.ID] != wantReview || running != active {
			t.Fatalf("got %+v, want %d %d active=%v", got, wantDev, wantReview, active)
		}
	}
	claim(testAgent, dev.ID, 5)
	now = now.Add(2 * time.Minute)
	usage(120, 0, true)
	claim(testAgent, dev.ID, 10)
	now = now.Add(3 * time.Minute)
	if _, err := e.core.ReleaseCard(ctx, testAgent, card.ID); err != nil {
		t.Fatal(err)
	}
	usage(300, 0, false)
	now = now.Add(time.Hour)
	claim(testAgent, dev.ID, 1)
	now = now.Add(5 * time.Minute)
	usage(360, 0, false)
	claim(testAgent, dev.ID, 2)
	now = now.Add(30 * time.Second)
	if _, err := e.core.ReleaseCard(ctx, testAgent, card.ID); err != nil {
		t.Fatal(err)
	}
	usage(390, 0, false)
	// Reviewer can hold the same card after movement.
	if _, err := e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err != nil {
		t.Fatal(err)
	}
	claim(codex, reviewer.ID, 5)
	now = now.Add(time.Minute)
	usage(390, 60, true)
}

func TestCardEngineerLeaseUsageLegacyAndPrune(t *testing.T) {
	now := claimNow
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	ctx := t.Context()
	dev, _, _ := e.twoDevOneReview(t)
	card := e.card(t, colDoing, "legacy")
	makeClaim := func() {
		t.Helper()
		if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: dev.ID, LeaseMinutes: 10}); err != nil {
			t.Fatal(err)
		}
	}
	makeClaim()
	now = now.Add(time.Minute)
	if _, err := e.core.ReleaseCard(ctx, testAgent, card.ID); err != nil {
		t.Fatal(err)
	}
	// Simulate an old database record with activity history but no durable ledger.
	old := e.stored(t, card.ID)
	old.LeaseUsage = nil
	if err := e.db.Card().Save(ctx, old); err != nil {
		t.Fatal(err)
	}
	assert := func(seconds int64, partial bool) {
		t.Helper()
		got, err := e.core.CardEngineerLeaseUsage(ctx, e.stored(t, card.ID))
		if err != nil {
			t.Fatal(err)
		}
		if got.Partial != partial || len(got.Engineers) != 1 || got.Engineers[0].Seconds != seconds || got.Engineers[0].EngineerID != dev.ID || got.Engineers[0].Name != dev.Name {
			t.Fatalf("usage %+v, want %d, partial %v", got, seconds, partial)
		}
	}
	assert(60, true)
	before := e.stored(t, card.ID)
	e.db.AutoMigrate(true)
	after := e.stored(t, card.ID)
	if after.LeaseUsage == nil || after.Version != before.Version || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("migration lost state or changed task metadata")
	}
	if err := e.db.Event().Prune(ctx, e.board.ID, 0); err != nil {
		t.Fatal(err)
	}
	assert(60, true)
	makeClaim()
	now = now.Add(2 * time.Minute)
	if _, err := e.core.UnbindEngineer(ctx, testActor, e.board.ID, dev.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	// Unbinding ends attribution and pruning doesn't discard the persisted total.
	if err := e.db.Event().Prune(ctx, e.board.ID, 0); err != nil {
		t.Fatal(err)
	}
	assert(180, true)
}
