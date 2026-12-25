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

// The real dispatch path completes both stages through FinishCard, not
// ReleaseCard. Handover intentionally emits no separate released event.
func TestEngineerLeaseUsageFormalHandoverAndLegacyMove(t *testing.T) {
	now := claimNow
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	ctx := t.Context()
	dev, _, reviewer := e.twoDevOneReview(t)
	card := e.card(t, colDoing, "handover")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: dev.ID, LeaseMinutes: 5}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := e.core.FinishCard(ctx, testAgent, card.ID, kanban.FinishCardInput{Summary: "研发完成"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.ClaimCard(ctx, codex, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID, LeaseMinutes: 5}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(53 * time.Second)
	if _, err := e.core.FinishCard(ctx, codex, card.ID, kanban.FinishCardInput{Summary: "独立审查完成"}); err != nil {
		t.Fatal(err)
	}
	want := map[int64]int64{dev.ID: 120, reviewer.ID: 53}
	assert := func(partial bool) {
		t.Helper()
		got, err := e.core.CardEngineerLeaseUsage(ctx, e.stored(t, card.ID))
		if err != nil {
			t.Fatal(err)
		}
		if got.Partial != partial || len(got.Engineers) != 2 {
			t.Fatalf("usage %v want partial=%v", got, partial)
		}
		for _, row := range got.Engineers {
			if row.Active || row.Seconds != want[row.EngineerID] {
				t.Fatalf("unexpected handover total %+v", row)
			}
		}
	}
	assert(false)
	// The historical release was represented by agent move events only.
	old := e.stored(t, card.ID)
	old.LeaseUsage = nil
	if err := e.db.Card().Save(ctx, old); err != nil {
		t.Fatal(err)
	}
	assert(true)
	e.db.AutoMigrate(true)
	assert(true)
	e.db.AutoMigrate(true)
	assert(true)
}

func TestEngineerLeaseUsageExpiredTransferKeepsSeparateTotals(t *testing.T) {
	now := claimNow
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	ctx := t.Context()
	first, _, _ := e.twoDevOneReview(t)
	team, err := e.core.RecruitEngineer(ctx, testActor, e.board.ID, first.RoleID, "same role second slot")
	if err != nil {
		t.Fatal(err)
	}
	var second *kanban.Engineer
	for _, member := range team {
		if member.ID != first.ID && member.RoleID == first.RoleID {
			second = member
		}
	}
	if second == nil {
		t.Fatal("missing same-role transfer engineer")
	}
	card := e.card(t, colDoing, "expired transfer")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: first.ID, LeaseMinutes: 1}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(4 * time.Minute)
	if _, err := e.core.ClaimCard(ctx, codex, card.ID, kanban.ClaimCardInput{EngineerID: second.ID, LeaseMinutes: 5}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(45 * time.Second)
	detail, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	active, err := e.core.CardEngineerLeaseUsage(ctx, detail.Card)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]kanban.EngineerLeaseTime{}
	for _, row := range active.Engineers {
		got[row.EngineerID] = row
	}
	if active.Partial || got[first.ID].Seconds != 60 || got[first.ID].Active || got[second.ID].Seconds != 45 || !got[second.ID].Active {
		t.Fatalf("transfer totals: %+v", active)
	}
	if _, err = e.core.ReleaseCard(ctx, codex, card.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	done, err := e.core.CardEngineerLeaseUsage(ctx, e.stored(t, card.ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range done.Engineers {
		if row.Active || row.Seconds != got[row.EngineerID].Seconds {
			t.Fatalf("release counted twice: %+v", row)
		}
	}
}

func TestLegacyLeaseUsageKeepClaimMoveAndMissingHistory(t *testing.T) {
	now := claimNow
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	ctx := t.Context()
	dev, _, _ := e.twoDevOneReview(t)
	card := e.card(t, colTodo, "kept active")
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{EngineerID: dev.ID, LeaseMinutes: 10}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	if _, err := e.core.MoveCard(ctx, testAgent, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), KeepClaimForEngineerID: dev.ID}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(45 * time.Second)
	old := e.stored(t, card.ID)
	old.LeaseUsage = nil
	if err := e.db.Card().Save(ctx, old); err != nil {
		t.Fatal(err)
	}
	usage, err := e.core.CardEngineerLeaseUsage(ctx, e.stored(t, card.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !usage.Partial || len(usage.Engineers) != 1 || usage.Engineers[0].Seconds != 50 || !usage.Engineers[0].Active {
		t.Fatalf("keep-claim move ended lease prematurely: %+v", usage)
	}
	// Incomplete legacy history cannot invent earlier occupancy. Begin the
	// known live lease at first observation, retain Partial permanently.
	if err := e.db.Event().Prune(ctx, e.board.ID, 0); err != nil {
		t.Fatal(err)
	}
	old = e.stored(t, card.ID)
	old.LeaseUsage = nil
	if err := e.core.RestoreLegacyLeaseUsage(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Card().Save(ctx, old); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Second)
	usage, err = e.core.CardEngineerLeaseUsage(ctx, e.stored(t, card.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !usage.Partial || len(usage.Engineers) != 1 || usage.Engineers[0].Seconds != 30 || !usage.Engineers[0].Active {
		t.Fatalf("unobserved earlier lease time was fabricated: %+v", usage)
	}
}
