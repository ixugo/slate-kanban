package kanban_test

import (
	"errors"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestDeliveryReviewAtomicApproveAndReturn(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	review := e.card(t, colReview, "Still under AI review")
	if _, err := e.core.ReviewDelivery(ctx, testActor, review.ID, kanban.DeliveryReviewInput{Decision: "approve", Version: &review.Version}); err == nil {
		t.Fatal("premature human approval")
	}
	card := e.card(t, colDone, "Deliver a report")
	if _, err := e.core.ReviewDelivery(ctx, testAgent, card.ID, kanban.DeliveryReviewInput{Decision: "approve", Version: &card.Version}); !errors.Is(err, kanban.ErrHumanOnly) {
		t.Fatal(err)
	}
	if _, err := e.core.ReviewDelivery(ctx, testActor, card.ID, kanban.DeliveryReviewInput{Decision: "return", Version: &card.Version}); err == nil {
		t.Fatal("empty return reason accepted")
	}
	invalid := card.Version - 1
	if _, err := e.core.ReviewDelivery(ctx, testActor, card.ID, kanban.DeliveryReviewInput{Decision: "approve", Version: &invalid}); !errors.Is(err, kanban.ErrCardVersionConflict) {
		t.Fatal(err)
	}
	returned, err := e.core.ReviewDelivery(ctx, testActor, card.ID, kanban.DeliveryReviewInput{Decision: "return", Reason: "Missing test evidence", Version: &card.Version})
	if err != nil || returned.Done || returned.ColumnID != e.col(colDoing) || len(returned.Comments) != 1 || !strings.Contains(returned.Comments[0].Body, "Missing test evidence") {
		t.Fatalf("%+v %v", returned, err)
	}
	if _, err = e.core.ReviewDelivery(ctx, testActor, card.ID, kanban.DeliveryReviewInput{Decision: "approve", Version: &returned.Version}); err == nil {
		t.Fatal("approved development directly")
	}
	approved := e.card(t, colDone, "Verified report")
	done, err := e.core.ReviewDelivery(ctx, testActor, approved.ID, kanban.DeliveryReviewInput{Decision: "approve", Version: &approved.Version})
	if err != nil || !done.Done || !done.DeliveryApproved || done.ColumnID != e.col(colDone) || len(done.Comments) != 1 || !strings.Contains(done.Comments[0].Body, "slate-delivery-review:approved") {
		t.Fatalf("%+v %v", done, err)
	}
}

func TestDeliveryReviewDoesNotBypassMergeOrActiveClaim(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	card := e.card(t, colReview, "Dedicated branch")
	branch := "slate/" + strings.ToLower(card.Key) + "-work"
	updated, err := e.core.UpdateCard(ctx, testActor, card.ID, kanban.UpdateCardInput{Branch: &branch})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := e.core.ReviewDelivery(ctx, testActor, card.ID, kanban.DeliveryReviewInput{Decision: "approve", Version: &updated.Version})
	if err == nil || pending != nil {
		t.Fatalf("%+v %v", pending, err)
	}
	claimed, err := e.core.ClaimCard(ctx, testAgent, card.ID, kanban.ClaimCardInput{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.ReviewDelivery(ctx, testActor, card.ID, kanban.DeliveryReviewInput{Decision: "return", Reason: "Fix", Version: &claimed.Version}); !errors.Is(err, kanban.ErrCardClaimed) {
		t.Fatal(err)
	}
}

func TestHumanOnlyDeliveryRejectsImpossiblePendingMerge(t *testing.T) {
	e := newCardEnv(t)
	ctx := t.Context()
	card := e.card(t, colReview, "Manual branch verification")
	branch := "slate/" + strings.ToLower(card.Key) + "-work"
	humanOnly := true
	updated, err := e.core.UpdateCard(ctx, testActor, card.ID, kanban.UpdateCardInput{Branch: &branch, HumanOnly: &humanOnly})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.ReviewDelivery(ctx, testActor, card.ID, kanban.DeliveryReviewInput{Decision: "approve", Version: &updated.Version}); err == nil {
		t.Fatal("promised an automatic merge for an unclaimable card")
	}
	detail, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil || detail.Done || len(detail.Comments) != 0 {
		t.Fatalf("unexpected pending approval: %+v %v", detail, err)
	}
}
