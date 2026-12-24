package kanban_test

import (
	"errors"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestClaimBoundCardBySameRoleMember(t *testing.T) {
	e := newClaimEnv(t)
	ctx := t.Context()
	first, different, reviewer := e.twoDevOneReview(t)
	team, err := e.core.RecruitEngineer(ctx, testActor, e.board.ID, first.RoleID, "same role second slot")
	if err != nil {
		t.Fatal(err)
	}
	var second *kanban.Engineer
	for _, m := range team {
		if m.ID != first.ID && m.RoleID == first.RoleID {
			second = m
		}
	}
	if second == nil {
		t.Fatal("missing second slot")
	}
	newBound := func(title string) *kanban.Card {
		t.Helper()
		c := e.card(t, colDoing, title)
		if _, err := e.core.UpdateCard(ctx, testActor, c.ID, kanban.UpdateCardInput{EngineerID: new(first.ID)}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	busy, free := newBound("first slot busy"), newBound("same role can take")
	if _, err := e.core.ClaimCard(ctx, testAgent, busy.ID, kanban.ClaimCardInput{EngineerID: first.ID, FreshOnly: true}); err != nil {
		t.Fatal(err)
	}
	for _, fresh := range []bool{false, true} {
		if _, err := e.core.ClaimCard(ctx, testAgent, busy.ID, kanban.ClaimCardInput{EngineerID: second.ID, FreshOnly: fresh}); !errors.Is(err, kanban.ErrCardClaimed) {
			t.Fatalf("same actor and role cannot steal an effective lease: fresh=%v %v", fresh, err)
		}
	}
	if current := e.stored(t, busy.ID); current.ClaimEngineerID != first.ID {
		t.Fatal("failed claims changed the existing lease")
	}
	report, err := e.core.DispatchStatus(ctx, e.board.ID)
	if err != nil {
		t.Fatal(err)
	}
	ready := false
	for _, row := range report.Queue {
		if row.CardID == free.ID && row.Reason == "ready" {
			ready = true
		}
	}
	if !ready {
		t.Fatalf("dispatch report should count the free same-role slot: %+v", report)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, free.ID, kanban.ClaimCardInput{EngineerID: different.ID, FreshOnly: true}); !errors.Is(err, kanban.ErrEngineerBound) {
		t.Fatalf("different role must be rejected: %v", err)
	}
	got, err := e.core.ClaimCard(ctx, testAgent, free.ID, kanban.ClaimCardInput{EngineerID: second.ID, FreshOnly: true})
	if err != nil || got.ClaimEngineerID != second.ID || got.EngineerID != first.ID {
		t.Fatalf("same role explicit claim must work without mutating the bound slot: %+v %v", got, err)
	}
	if _, err := e.core.ReleaseCard(ctx, testAgent, free.ID); err != nil {
		t.Fatal(err)
	}
	got, err = e.core.NextCard(ctx, codex, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing), EngineerID: second.ID, FreshOnly: true})
	if err != nil || got == nil || got.ID != free.ID || got.ClaimEngineerID != second.ID {
		t.Fatalf("NextCard should claim same-role work: %+v %v", got, err)
	}
	if _, err := e.core.ReleaseCard(ctx, codex, free.ID); err != nil {
		t.Fatal(err)
	}
	got, err = e.core.ClaimCard(ctx, codex, free.ID, kanban.ClaimCardInput{FreshOnly: true})
	if err != nil || got.ClaimEngineerID != second.ID {
		t.Fatalf("implicit claim should use free same-role member: %+v %v", got, err)
	}
	if _, err := e.core.ReleaseCard(ctx, codex, free.ID); err != nil {
		t.Fatal(err)
	}
	got, err = e.core.NextCard(ctx, codex, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing), FreshOnly: true})
	if err != nil || got == nil || got.ID != free.ID || got.ClaimEngineerID != second.ID {
		t.Fatalf("implicit NextCard should use free same-role member: %+v %v", got, err)
	}
	if _, err := e.core.ReleaseCard(ctx, codex, free.ID); err != nil {
		t.Fatal(err)
	}
	e.holdUntil(t, busy.ID, testAgent.Name, claimNow)
	got, err = e.core.ClaimCard(ctx, codex, busy.ID, kanban.ClaimCardInput{EngineerID: second.ID, FreshOnly: true})
	if err != nil || got.ClaimEngineerID != second.ID || got.EngineerID != first.ID {
		t.Fatalf("expired lease must allow same-role takeover: %+v %v", got, err)
	}
	review := e.card(t, colReview, "review should ignore development binding")
	if _, err := e.core.UpdateCard(ctx, testActor, review.ID, kanban.UpdateCardInput{EngineerID: new(first.ID)}); err != nil {
		t.Fatal(err)
	}
	if got, err := e.core.ClaimCard(ctx, codex, review.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID, FreshOnly: true}); err != nil || got.ClaimEngineerID != reviewer.ID || got.EngineerID != first.ID {
		t.Fatalf("review unchanged: %+v %v", got, err)
	}
}
