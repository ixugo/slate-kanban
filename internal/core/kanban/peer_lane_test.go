package kanban_test

import (
	"strings"
	"testing"
	"time"
	"uuid"

	"slate-kanban/internal/core/kanban"
)

func TestPeerLaneIndependentLeasesAndNoOrdinaryAuthority(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	team := e.setEngineers(t, []member{{Name: "dev", Kind: kanban.EngineerDev, Prompt: "开发"}, {Name: "review", Kind: kanban.EngineerReview, Prompt: "测试"}})
	dev := kanban.Actor{Kind: kanban.ActorAgent, Name: team[0].Name}
	rev := kanban.Actor{Kind: kanban.ActorAgent, Name: team[1].Name}
	card := e.card(t, colDoing, "同行澄清")
	claim := func(a kanban.Actor, id, seat int64) *kanban.CardDetail {
		t.Helper()
		d, err := e.core.ClaimCard(ctx, a, id, kanban.ClaimCardInput{EngineerID: seat})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	claim(dev, card.ID, team[0].ID)
	if _, err := e.core.FinishCard(ctx, dev, card.ID, kanban.FinishCardInput{ColumnID: e.col(colReview), Summary: "候选"}); err != nil {
		t.Fatal(err)
	}
	r := claim(rev, card.ID, team[1].ID)
	head := strings.Repeat("a", 40)
	origin := &kanban.PeerLaneOrigin{Developer: kanban.PeerLaneParticipant{SeatID: team[0].ID, RoleID: team[0].RoleID, Host: "codex", Model: "fixture", Effort: "medium"}, Reviewer: kanban.PeerLaneParticipant{SeatID: team[1].ID, RoleID: team[1].RoleID, Host: "codex", Model: "fixture", Effort: "high"}}
	ask := &kanban.PeerDialogue{Kind: "ask", Head: head, Text: "为何是42？", Lane: origin}
	if _, err := e.core.MoveCard(ctx, rev, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ExpectedVersion: &r.Version, DispatchFeedbackDigest: kanban.DispatchFeedbackDigest(r.Comments, rev.Name), ReturnReason: "clarification", Peer: ask}); err != nil {
		t.Fatal(err)
	}
	busyDev := e.card(t, colDoing, "其他研发")
	busyRev := e.card(t, colReview, "其他审查")
	d1 := claim(dev, busyDev.ID, team[0].ID)
	r1 := claim(rev, busyRev.ID, team[1].ID)
	get := func(id int64) *kanban.CardDetail {
		t.Helper()
		v, err := e.core.GetCardDetail(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if kanban.FreshDispatchEligible(get(card.ID).CardView, time.Now()) {
		t.Fatal("peer pending entered ordinary queue")
	}
	if _, err := e.core.ClaimCard(ctx, dev, card.ID, kanban.ClaimCardInput{EngineerID: team[0].ID}); err == nil {
		t.Fatal("ordinary claim bypassed peer lane")
	}
	if _, err := e.core.MoveCard(ctx, dev, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err == nil {
		t.Fatal("ordinary move bypassed peer lane")
	}
	claimPeer := func() *kanban.CardDetail {
		t.Helper()
		f := kanban.NewPeerLaneFence(get(card.ID))
		type result struct {
			card *kanban.CardDetail
			err  error
		}
		results := make(chan result, 2)
		for range 2 {
			go func() {
				p, err := e.core.ClaimPeerLane(ctx, card.ID, f, uuid.NewV4().String())
				results <- result{p, err}
			}()
		}
		var p *kanban.CardDetail
		for range 2 {
			r := <-results
			if r.err == nil {
				if p != nil {
					t.Fatal("duplicate concurrent peer lease")
				}
				p = r.card
			}
		}
		if p == nil || p.ClaimActive || p.ClaimEngineerID != 0 {
			t.Fatal("peer missing or used ordinary lease")
		}
		if _, err := e.core.ClaimPeerLane(ctx, card.ID, f, uuid.NewV4().String()); err == nil {
			t.Fatal("duplicate stale claim")
		}
		return p
	}
	complete := func(p *kanban.CardDetail, a kanban.Actor, outcome, text string) *kanban.CardDetail {
		t.Helper()
		f := kanban.NewPeerLaneFence(p)
		digest := kanban.DispatchFeedbackDigest(p.Comments, a.Name)
		wrong := f
		wrong.Head = strings.Repeat("b", 40)
		if _, err := e.core.CompletePeerLane(ctx, card.ID, wrong, digest, outcome, text); err == nil {
			t.Fatal("wrong head")
		}
		if _, err := e.core.CompletePeerLane(ctx, card.ID, f, digest, "passed", "fake approval"); err == nil {
			t.Fatal("peer approval allowed")
		}
		now = now.Add(3 * time.Second)
		done, err := e.core.CompletePeerLane(ctx, card.ID, f, digest, outcome, text)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.core.CompletePeerLane(ctx, card.ID, f, digest, outcome, text); err == nil {
			t.Fatal("duplicate accepted")
		}
		return done
	}
	p := claimPeer()
	if p.PeerLane.Phase != kanban.EngineerDev {
		t.Fatal("wrong phase")
	}
	p = complete(p, dev, "answer_peer", "42是既有边界")
	if p.ColumnID != e.col(colReview) || p.PeerLane.Phase != kanban.EngineerReview {
		t.Fatal("review did not receive immediately")
	}
	p = claimPeer()
	p = complete(p, rev, "ask_peer", "另一边界？")
	p = claimPeer()
	p = complete(p, dev, "answer_peer", "仍为原候选")
	p = claimPeer()
	f := kanban.NewPeerLaneFence(p)
	if _, err := e.core.CompletePeerLane(ctx, card.ID, f, kanban.DispatchFeedbackDigest(p.Comments, rev.Name), "ask_peer", "第三问"); err == nil {
		t.Fatal("budget bypass")
	}
	p = complete(p, rev, "continue_review", "已澄清，正常审查")
	if p.PeerLane != nil || p.ClaimActive || p.ColumnID != e.col(colReview) || p.PendingAcceptance {
		t.Fatal("peer delivered or not released")
	}
	for _, before := range []*kanban.CardDetail{d1, r1} {
		after := get(before.ID)
		if after.Version != before.Version || after.ClaimedBy != before.ClaimedBy || after.ClaimEngineerID != before.ClaimEngineerID || !after.ClaimActive {
			t.Fatal("other normal lease changed")
		}
	}
	if returns, err := e.core.ReviewReturns(ctx, e.board.ID); err != nil || len(returns) != 0 {
		t.Fatalf("peer counted as technical return %v %v", returns, err)
	}
	usage, err := e.core.CardEngineerLeaseUsage(ctx, p.Card)
	if err != nil || len(usage.Engineers) != 2 {
		t.Fatalf("peer lease usage %v %v", usage, err)
	}
	for _, row := range usage.Engineers {
		if row.Seconds != 6 || row.Active {
			t.Fatalf("peer real lease duration not counted exactly once: %+v", row)
		}
	}
}

func TestPeerLaneExpiryRestartAndExplicitCancellation(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 25, 7, 0, 0, 0, time.UTC)
	e := newCardEnv(t, kanban.WithClock(func() time.Time { return now }))
	team := e.setEngineers(t, []member{{Name: "dev", Kind: kanban.EngineerDev, Prompt: "开发"}, {Name: "review", Kind: kanban.EngineerReview, Prompt: "测试"}})
	dev := kanban.Actor{Kind: kanban.ActorAgent, Name: team[0].Name}
	rev := kanban.Actor{Kind: kanban.ActorAgent, Name: team[1].Name}
	card := e.card(t, colDoing, "peer recovery")
	if _, err := e.core.ClaimCard(ctx, dev, card.ID, kanban.ClaimCardInput{EngineerID: team[0].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.FinishCard(ctx, dev, card.ID, kanban.FinishCardInput{ColumnID: e.col(colReview), Summary: "candidate"}); err != nil {
		t.Fatal(err)
	}
	r, err := e.core.ClaimCard(ctx, rev, card.ID, kanban.ClaimCardInput{EngineerID: team[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	origin := &kanban.PeerLaneOrigin{Developer: kanban.PeerLaneParticipant{SeatID: team[0].ID, RoleID: team[0].RoleID, Host: "codex", Model: "fixture"}, Reviewer: kanban.PeerLaneParticipant{SeatID: team[1].ID, RoleID: team[1].RoleID, Host: "codex", Model: "fixture"}}
	if _, err = e.core.MoveCard(ctx, rev, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ExpectedVersion: &r.Version, DispatchFeedbackDigest: kanban.DispatchFeedbackDigest(r.Comments, rev.Name), ReturnReason: "clarification", Peer: &kanban.PeerDialogue{Kind: "ask", Head: strings.Repeat("a", 40), Text: "question", Lane: origin}}); err != nil {
		t.Fatal(err)
	}
	get := func() *kanban.CardDetail {
		t.Helper()
		d, err := e.core.GetCardDetail(ctx, card.ID)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for i := 1; i <= kanban.PeerLaneMaxAttempts; i++ {
		p, err := e.core.ClaimPeerLane(ctx, card.ID, kanban.NewPeerLaneFence(get()), uuid.NewV4().String())
		if err != nil {
			t.Fatal(err)
		}
		f := kanban.NewPeerLaneFence(p)
		e.core = kanban.NewCore(e.db, kanban.WithClock(func() time.Time { return now }))
		if _, err = e.core.ClaimPeerLane(ctx, card.ID, f, uuid.NewV4().String()); err == nil {
			t.Fatal("restart duplicated live peer lease")
		}
		now = now.Add(kanban.PeerLaneLease + time.Second)
		if _, err = e.core.CompletePeerLane(ctx, card.ID, f, kanban.DispatchFeedbackDigest(p.Comments, dev.Name), "answer_peer", "late"); err == nil {
			t.Fatal("expired receipt accepted")
		}
	}
	expired := get()
	if expired.PeerLane.Ready(now) {
		t.Fatal("expired budget ready")
	}
	if err = e.core.ParkPeerLane(ctx, card.ID, kanban.NewPeerLaneFence(expired), "retry exhausted"); err != nil {
		t.Fatal(err)
	}
	p := get()
	if p.PeerLane == nil || p.PeerLane.Blocked == "" || p.ClaimActive {
		t.Fatal("peer park missing")
	}
	usage, err := e.core.CardEngineerLeaseUsage(ctx, p.Card)
	if err != nil {
		t.Fatal(err)
	}
	var spent int64
	for _, row := range usage.Engineers {
		if row.EngineerID == team[0].ID {
			spent = row.Seconds
		}
	}
	if spent != int64(kanban.PeerLaneMaxAttempts)*int64(kanban.PeerLaneLease.Seconds()) {
		t.Fatalf("expired peer lease time %d", spent)
	}
	if _, err = e.core.ReleaseCard(ctx, testActor, card.ID); err != nil {
		t.Fatal(err)
	}
	if get().PeerLane != nil {
		t.Fatal("explicit human cancellation did not release lane")
	}
}

func TestPeerLaneCancellationRetainsFenceUntilOwnerStops(t *testing.T) {
	ctx := t.Context()
	e := newCardEnv(t)
	team := e.setEngineers(t, []member{{Name: "dev", Kind: kanban.EngineerDev, Prompt: "开发"}, {Name: "review", Kind: kanban.EngineerReview, Prompt: "测试"}})
	dev := kanban.Actor{Kind: kanban.ActorAgent, Name: team[0].Name}
	rev := kanban.Actor{Kind: kanban.ActorAgent, Name: team[1].Name}
	card := e.card(t, colDoing, "cancel peer")
	if _, err := e.core.ClaimCard(ctx, dev, card.ID, kanban.ClaimCardInput{EngineerID: team[0].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.FinishCard(ctx, dev, card.ID, kanban.FinishCardInput{ColumnID: e.col(colReview), Summary: "candidate"}); err != nil {
		t.Fatal(err)
	}
	r, err := e.core.ClaimCard(ctx, rev, card.ID, kanban.ClaimCardInput{EngineerID: team[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	origin := &kanban.PeerLaneOrigin{Developer: kanban.PeerLaneParticipant{SeatID: team[0].ID, RoleID: team[0].RoleID, Host: "codex", Model: "fixture"}, Reviewer: kanban.PeerLaneParticipant{SeatID: team[1].ID, RoleID: team[1].RoleID, Host: "codex", Model: "fixture"}}
	if _, err = e.core.MoveCard(ctx, rev, card.ID, kanban.MoveCardInput{ColumnID: e.col(colDoing), ExpectedVersion: &r.Version, DispatchFeedbackDigest: kanban.DispatchFeedbackDigest(r.Comments, rev.Name), ReturnReason: "clarification", Peer: &kanban.PeerDialogue{Kind: "ask", Head: strings.Repeat("a", 40), Text: "question", Lane: origin}}); err != nil {
		t.Fatal(err)
	}
	pending, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	held, err := e.core.ClaimPeerLane(ctx, card.ID, kanban.NewPeerLaneFence(pending), uuid.NewV4().String())
	if err != nil {
		t.Fatal(err)
	}
	f := kanban.NewPeerLaneFence(held)
	if _, err = e.core.ReleaseCard(ctx, testActor, card.ID); err != nil {
		t.Fatal(err)
	}
	stopping, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil || stopping.PeerLane == nil || !stopping.PeerLane.Cancelled || !stopping.PeerLane.Active(time.Now()) {
		t.Fatal("human cancellation opened simultaneous normal work")
	}
	if _, err = e.core.ClaimCard(ctx, dev, card.ID, kanban.ClaimCardInput{EngineerID: team[0].ID}); err == nil {
		t.Fatal("normal claim during peer stop")
	}
	if _, err = e.core.MoveCard(ctx, testActor, card.ID, kanban.MoveCardInput{ColumnID: e.col(colReview)}); err == nil {
		t.Fatal("human move bypassed live peer stop")
	}
	if _, err = e.core.CompletePeerLane(ctx, card.ID, f, kanban.DispatchFeedbackDigest(held.Comments, dev.Name), "answer_peer", "late"); err == nil {
		t.Fatal("late peer receipt applied")
	}
	if err = e.core.ReleasePeerLane(ctx, card.ID, f, "context canceled"); err != nil {
		t.Fatal(err)
	}
	stopped, err := e.core.GetCardDetail(ctx, card.ID)
	if err != nil || stopped.PeerLane != nil || stopped.AutoClaimAfter <= time.Now().UnixMilli() {
		t.Fatal("peer owner stop did not release safely")
	}
}
