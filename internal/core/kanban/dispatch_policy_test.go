package kanban_test

import (
	"errors"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

func TestFreshDispatchPriority(t *testing.T) {
	e := newClaimEnv(t)
	low := e.card(t, colDoing, "first by position")
	high := e.card(t, colDoing, "higher priority")
	priority := 3
	if _, err := e.core.UpdateCard(t.Context(), testActor, high.ID, kanban.UpdateCardInput{Priority: &priority}); err != nil {
		t.Fatal(err)
	}
	got, err := e.core.NextCard(t.Context(), testAgent, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing), FreshOnly: true})
	if err != nil || got == nil || got.ID != high.ID {
		t.Fatalf("fresh dispatch must pick priority %d ahead of position %d; got %v, %v", high.ID, low.ID, got, err)
	}
}

// Compare the exact snapshot functions used by desktop with transactional
// automatic NextCard and ClaimCard on the same data, without invoking an agent.
func TestFreshDispatchSnapshotParity(t *testing.T) {
	e := newClaimEnv(t)
	dev, other, reviewer := e.twoDevOneReview(t)
	ctx := t.Context()
	makeCard := func(title string, update func(*kanban.Card)) *kanban.Card {
		t.Helper()
		card := e.card(t, colDoing, title)
		c := e.stored(t, card.ID)
		if update != nil {
			c.Priority = 3
			update(c)
			if err := e.db.Card().Save(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
		return c
	}
	dep := e.card(t, colTodo, "unfinished dependency")
	blocked := makeCard("waiting", func(c *kanban.Card) { c.WaitsOn = []int64{dep.ID} })
	human := makeCard("human", func(c *kanban.Card) { c.HumanOnly = true })
	pending := makeCard("pending acceptance", func(c *kanban.Card) { c.PendingAcceptance = true })
	cooldown := makeCard("cooldown", func(c *kanban.Card) { c.AutoClaimAfter = claimNow.Add(time.Minute).UnixMilli() })
	held := makeCard("held", func(c *kanban.Card) {
		c.ClaimedBy, c.ClaimExpiresAt = testAgent.Name, new(claimNow.Add(time.Minute))
	})
	bound := makeCard("bound to other engineer", func(c *kanban.Card) { c.EngineerID = other.ID })
	archived := makeCard("archived", func(c *kanban.Card) { c.ArchivedAt = new(claimNow) })
	e.card(t, colDoing, "lower priority")
	expired := makeCard("expired, eligible", func(c *kanban.Card) {
		c.ClaimedBy, c.ClaimExpiresAt = codex.Name, new(claimNow)
	})
	snap, err := e.core.BoardSnapshot(ctx, e.board.ID)
	if err != nil {
		t.Fatal(err)
	}
	var winner *kanban.CardView
	for _, c := range snap.Cards {
		if c.ColumnID != e.col(colDoing) || !kanban.FreshDispatchEligible(c, claimNow) || !kanban.DispatchEngineerMatches(c.Card, dev, snap.Engineers, false) {
			continue
		}
		if winner == nil || kanban.CompareDispatchCards(c.Card, false, true, winner.Card, false, true) < 0 {
			winner = c
		}
	}
	if winner == nil || winner.ID != expired.ID {
		t.Fatalf("snapshot expected %d, found %+v", expired.ID, winner)
	}

	// The desktop and MCP fresh flags must reject the same forbidden cards.
	for _, tc := range []struct {
		card *kanban.Card
		want error
	}{
		{blocked, kanban.ErrCardWaiting},
		{human, kanban.ErrCardHumanOnly},
		{pending, kanban.ErrCardHumanOnly},
		{cooldown, kanban.ErrCardClaimed},
		{held, kanban.ErrCardClaimed},
		{bound, kanban.ErrEngineerBound},
		{archived, kanban.ErrCardArchived},
	} {
		for _, desktop := range []bool{false, true} {
			_, err := e.core.ClaimCard(ctx, testAgent, tc.card.ID, kanban.ClaimCardInput{
				FreshOnly: !desktop, DesktopDispatch: desktop, EngineerID: dev.ID,
			})
			if !errors.Is(err, tc.want) {
				t.Errorf("%s desktop=%v got %v, want %v", tc.card.Title, desktop, err, tc.want)
			}
		}
	}
	got, err := e.core.NextCard(ctx, testAgent, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colDoing), FreshOnly: true, EngineerID: dev.ID})
	if err != nil || got == nil || got.ID != winner.ID {
		t.Fatalf("transactional NextCard does not match snapshot winner: %+v, %v", got, err)
	}
	if _, err := e.core.ReleaseCard(ctx, testAgent, got.ID); err != nil {
		t.Fatal(err)
	}
	got, err = e.core.ClaimCard(ctx, testAgent, winner.ID, kanban.ClaimCardInput{DesktopDispatch: true, EngineerID: dev.ID})
	if err != nil || got == nil || got.ID != winner.ID {
		t.Fatalf("desktop transactional claim does not match snapshot winner: %+v, %v", got, err)
	}

	review := e.card(t, colReview, "review")
	for _, desktop := range []bool{false, true} {
		_, err := e.core.ClaimCard(ctx, testAgent, review.ID, kanban.ClaimCardInput{FreshOnly: !desktop, DesktopDispatch: desktop, EngineerID: other.ID})
		if !errors.Is(err, kanban.ErrInvalidInput) {
			t.Errorf("development engineer cannot claim review (desktop=%v): %v", desktop, err)
		}
	}
	got, err = e.core.NextCard(ctx, testAgent, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colReview), FreshOnly: true, EngineerID: reviewer.ID})
	if err != nil || got == nil || got.ID != review.ID || got.ClaimEngineerID != reviewer.ID {
		t.Fatalf("reviewer should get review work: %+v %v", got, err)
	}
}

func TestFreshDispatchAcrossColumns(t *testing.T) {
	e := newClaimEnv(t)
	ctx := t.Context()
	dev, _, reviewer := e.twoDevOneReview(t)
	doing := e.card(t, colDoing, "started")
	todo := e.card(t, colTodo, "higher priority todo")
	high := 3
	if _, err := e.core.UpdateCard(ctx, testActor, todo.ID, kanban.UpdateCardInput{Priority: &high}); err != nil {
		t.Fatal(err)
	}
	cols := []int64{e.col(colTodo), e.col(colDoing)}
	next := func(want int64) {
		t.Helper()
		got, err := e.core.NextCard(ctx, testAgent, e.board.ID, kanban.NextCardInput{ColumnIDs: cols, FreshOnly: true, EngineerID: dev.ID})
		if err != nil || got == nil || got.ID != want {
			t.Fatalf("want %d, got %+v %v", want, got, err)
		}
		if _, err := e.core.ReleaseCard(ctx, testAgent, got.ID); err != nil {
			t.Fatal(err)
		}
	}
	next(todo.ID)
	if _, err := e.core.UpdateCard(ctx, testActor, doing.ID, kanban.UpdateCardInput{Priority: &high}); err != nil {
		t.Fatal(err)
	}
	next(doing.ID)
	cols[0], cols[1] = cols[1], cols[0] // Input order must not change selection.
	next(doing.ID)
	for _, in := range []kanban.NextCardInput{
		{ColumnID: e.col(colDoing), ColumnIDs: cols, FreshOnly: true},
		{ColumnIDs: cols},
		{ColumnIDs: []int64{e.col(colDoing), e.col(colReview)}, FreshOnly: true, EngineerID: reviewer.ID},
		{ColumnIDs: []int64{e.col(colDoing), e.col(colDone)}, FreshOnly: true},
		{ColumnIDs: []int64{e.col(colDoing), e.col(colIdea)}, FreshOnly: true},
		{ColumnIDs: []int64{e.col(colDoing), 999999}, FreshOnly: true},
	} {
		if _, err := e.core.NextCard(ctx, testAgent, e.board.ID, in); !errors.Is(err, kanban.ErrInvalidInput) {
			t.Errorf("invalid multi-column request %+v: %v", in, err)
		}
	}
}

func TestFreshDispatchDoesNotBypassMissingRole(t *testing.T) {
	e := newClaimEnv(t)
	dev, _, _ := e.twoDevOneReview(t)
	e.setEngineers(t, []member{{ID: dev.ID, Name: dev.Name, Kind: dev.Kind, Prompt: dev.Prompt}})
	ctx := t.Context()
	card := e.card(t, colReview, "review without reviewer")
	if got, err := e.core.NextCard(ctx, testAgent, e.board.ID, kanban.NextCardInput{ColumnID: e.col(colReview), FreshOnly: true}); err != nil || got != nil {
		t.Fatalf("review without a reviewer must queue: %+v %v", got, err)
	}
	if _, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{FreshOnly: true}); !errors.Is(err, kanban.ErrNoIdleEngineer) {
		t.Fatalf("claim cannot bypass the missing role: %v", err)
	}
}
