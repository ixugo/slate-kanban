package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

func TestDesktopGuardFourthReviewUsesOriginalProfileAndRealMCP(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	reviewer := *board.Engineers[2]
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: reviewer.Name}
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Repeated defects", ColumnID: flow.review})
	p := kanban.ReviewGuardProfile{Host: "codex", Model: "gpt-6.1-terra", Effort: "high"}
	req := dispatchWorkRequest{engineer: reviewer, review: true, profile: dispatchProfile{Host: "claude", Model: "different-capacity-model", Effort: "low"}}
	d := dispatchRun{core: core}
	for i := 1; i <= 4; i++ {
		if _, e := core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); e != nil {
			t.Fatal(e)
		}
		r := kanban.FailedReview{Summary: "Independent actual failed assertion", Blockers: []kanban.ReworkItem{{ID: fmt.Sprintf("R%d-01", i), Text: fmt.Sprintf("defect %d", i)}}, GuardProfile: &p}
		if _, e := core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: flow.dev, ReturnReason: "defect", FailedReview: &r}); e != nil {
			t.Fatal(e)
		}
		snap, e := core.BoardSnapshot(ctx, board.ID)
		if e != nil {
			t.Fatal(e)
		}
		job, ok := d.pickDispatchJob([]dispatchBoard{{snapshot: snap, flow: flow}}, req, nil, nil)
		if i < 4 {
			if ok {
				t.Fatalf("guard entered early at %d", i)
			}
			if _, e = core.MoveCard(ctx, human, card.ID, kanban.MoveCardInput{ColumnID: flow.review}); e != nil {
				t.Fatal(e)
			}
			continue
		}
		if !ok || !job.guard {
			t.Fatal("fourth failure didn't produce a guard job")
		}
		d.host = func(ctx context.Context, profile dispatchProfile, dir, prompt string, readOnly bool, session dispatchSession) (dispatchReply, error) {
			if !readOnly || profile.Host != p.Host || profile.Model != p.Model || profile.Effort != p.Effort || !session.guardReceipt || !strings.Contains(prompt, "Independent scheduler guard") {
				t.Fatal("wrong isolated guard invocation", profile)
			}
			payload := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_result","arguments":{"action":"inbox","reason":"No viable new diagnosis after four independent failures"}}}`)
			request, e := http.NewRequestWithContext(ctx, http.MethodPost, session.resultURL, bytes.NewReader(payload))
			if e != nil {
				return dispatchReply{}, e
			}
			request.Header.Set("Accept", "application/json, text/event-stream")
			request.Header.Set("Content-Type", "application/json")
			response, e := http.DefaultClient.Do(request)
			if e != nil {
				return dispatchReply{}, e
			}
			defer response.Body.Close()
			var body map[string]any
			if e = json.NewDecoder(response.Body).Decode(&body); e != nil {
				return dispatchReply{}, e
			}
			if _, ok := session.resultTool.Accepted(); !ok {
				t.Fatalf("scoped MCP receipt rejected: %+v", body)
			}
			return dispatchReply{}, nil
		}
		if e = d.handle(ctx, job, nil); e != nil {
			t.Fatal(e)
		}
		got, e := core.GetCardDetail(ctx, card.ID)
		if e != nil || got.ColumnID != flow.inbox || got.ClaimActive || got.ReviewLoop.Total != 4 || got.ReviewLoop.Decision.Action != "inbox" {
			t.Fatalf("guard outcome %+v %v", got, e)
		}
	}
}

// Simulate a human edit after the transaction committed its original lease,
// but before the scheduler received the detail snapshot from storage.
type guardClaimEditCore struct {
	kanban.Core
	human kanban.Actor
}

func (c guardClaimEditCore) ClaimReviewGuard(ctx context.Context, actor kanban.Actor, id int64, input kanban.ClaimReviewGuardInput) (*kanban.CardDetail, error) {
	detail, err := c.Core.ClaimReviewGuard(ctx, actor, id, input)
	if err != nil || detail == nil {
		return detail, err
	}
	if _, err = c.Core.AddComment(ctx, c.human, id, "Human changed feedback after claim"); err != nil {
		return nil, err
	}
	return c.Core.GetCardDetail(ctx, id)
}

func TestDesktopGuardSupersededSnapshotReleasesOriginalLease(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	reviewer := *board.Engineers[2]
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: reviewer.Name}
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Guard race", ColumnID: flow.review})
	for i := 1; i <= 4; i++ {
		if _, err := core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); err != nil {
			t.Fatal(err)
		}
		f := kanban.FailedReview{Summary: "Actual failed assertion", Blockers: []kanban.ReworkItem{{ID: fmt.Sprintf("R%d-01", i), Text: "Repeated failed check"}}, GuardProfile: &kanban.ReviewGuardProfile{Host: "codex", Model: "gpt-6.1-terra", Effort: "high"}}
		if _, err := core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: flow.dev, ReturnReason: "defect", FailedReview: &f}); err != nil {
			t.Fatal(err)
		}
		if i != 4 {
			if _, err := core.MoveCard(ctx, human, card.ID, kanban.MoveCardInput{ColumnID: flow.review}); err != nil {
				t.Fatal(err)
			}
		}
	}
	d := dispatchRun{core: guardClaimEditCore{Core: core, human: human}, host: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		t.Fatal("model called after claim was superseded")
		return dispatchReply{}, nil
	}}
	if err := d.handle(ctx, dispatchJob{guard: true, id: card.ID, engineer: reviewer}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ClaimActive || !got.ReviewLoop.GuardPending || got.ReviewLoop.Total != 4 {
		t.Fatalf("superseded guard did not release original lease: %+v %v", got, err)
	}
}

// Exercise the actual scheduler and scoped receipt endpoint after an isolated
// reviewer repeatedly cannot complete its test fixture. No model is called.
func TestDesktopContinuationExhaustionGuardInbox(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "reviewed implementation\n")
	initial := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	reviewer := *board.Engineers[2]
	profile := dispatchProfile{Host: "codex", Model: "gpt-6.1-terra", Effort: "high"}
	calls := 0
	sessions := t.TempDir()
	d := dispatchRun{core: core, sessions: sessions, host: func(_ context.Context, _ dispatchProfile, _, _ string, _ bool, s dispatchSession) (dispatchReply, error) {
		calls++
		if calls == 1 {
			if err := s.rememberThread(continueThread); err != nil {
				t.Fatal(err)
			}
		}
		return dispatchReply{Outcome: "continue", Summary: "Fixture binary missing; no assertion executed; next action rebuild fixture"}, nil
	}}
	var block *dispatchBlock
	job := dispatchJob{id: card.ID, review: true, engineer: reviewer, profile: profile, flow: flow, project: board.ProjectPath}
	if err := d.handle(ctx, job, &block); err == nil {
		t.Fatal("unexpected delivery")
	}
	if calls != 4 || block != nil {
		t.Fatalf("calls=%d in-memory block=%+v", calls, block)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClaimActive || got.ReviewLoop == nil || !got.ReviewLoop.GuardPending || got.ReviewLoop.Total != 0 || got.ReviewLoop.Validation.Kind != kanban.ContinuationGuardKind || got.ReviewLoop.Validation.TargetID() != "execution-continuation" {
		t.Fatalf("wrong freeze %+v", got.ReviewLoop)
	}
	// A fresh scheduler has no prior process-local blocked map.
	fresh := dispatchRun{core: core, sessions: sessions}
	snap, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := dispatchWorkRequest{engineer: reviewer, review: true, profile: profile}
	guard, ok := fresh.pickDispatchJob([]dispatchBoard{{snapshot: snap, flow: flow}}, req, nil, nil)
	if !ok || !guard.guard {
		t.Fatal("operational freeze did not survive scheduler restart")
	}
	fresh.host = func(ctx context.Context, p dispatchProfile, dir, prompt string, ro bool, s dispatchSession) (dispatchReply, error) {
		if !ro || p != profile || !s.guardReceipt || !strings.Contains(prompt, `"kind":"continuation"`) || !strings.Contains(prompt, "no assertion executed") {
			t.Fatal("guard has wrong role, model or evidence", p)
		}
		payload := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_result","arguments":{"action":"inbox","reason":"No verified fixture available; no product verdict"}}}`)
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, s.resultURL, bytes.NewReader(payload))
		if e != nil {
			return dispatchReply{}, e
		}
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			return dispatchReply{}, e
		}
		defer res.Body.Close()
		if _, ok := s.resultTool.Accepted(); !ok {
			t.Fatal("guard receipt rejected")
		}
		return dispatchReply{}, nil
	}
	if err := fresh.handle(ctx, guard, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ColumnID != flow.inbox || got.ClaimActive || got.PendingAcceptance || got.ReviewLoop.Total != 0 || got.ReviewLoop.Decision.Action != "inbox" || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != initial {
		t.Fatalf("guard fabricated approval or left task stuck: %+v", got)
	}
}

func TestDesktopContinuationGuardResumesOriginalNative(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "reviewed implementation\n")
	reviewer := *board.Engineers[2]
	job := dispatchJob{id: card.ID, review: true, engineer: reviewer, profile: dispatchProfile{Host: "codex", Model: "gpt-6.1-terra"}, flow: flow, project: board.ProjectPath}
	sessions := t.TempDir()
	var sessionDir, checkout string
	calls := 0
	d := dispatchRun{core: core, sessions: sessions, host: func(_ context.Context, p dispatchProfile, dir, prompt string, _ bool, s dispatchSession) (dispatchReply, error) {
		calls++
		if calls == 1 {
			sessionDir = s.dir
			checkout = dir
			if err := s.rememberThread(continueThread); err != nil {
				t.Fatal(err)
			}
		}
		return dispatchReply{Outcome: "continue", Summary: "No assertion ran because test service could not start"}, nil
	}}
	if err := d.handle(ctx, job, nil); err == nil {
		t.Fatal("missing operational freeze")
	}
	parked, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if parked.ReviewLoop.Validation.Profile.Effort != "" {
		t.Fatal("default effort provenance lost")
	}
	profile, err := guardProfile(ctx, job, parked)
	if err != nil || profile.Effort != "high" {
		t.Fatalf("default guard not high: %+v %v", profile, err)
	}
	guard := kanban.Actor{Kind: kanban.ActorAgent, Name: "scheduler-guard"}
	lease, err := core.ClaimReviewGuard(ctx, guard, card.ID, kanban.ClaimReviewGuardInput{EngineerID: reviewer.ID})
	if err != nil || lease == nil {
		t.Fatal(err)
	}
	decision := kanban.ResolveReviewGuardInput{Version: lease.ReviewLoop.GuardLeaseVersion, EngineerID: reviewer.ID, FeedbackDigest: kanban.DispatchFeedbackDigest(lease.Comments, guard.Name), Decision: kanban.ReviewGuardDecision{Action: "continue", Reason: "Try isolated startup with existing valid fixture", RootCause: "Missing startup path in isolated script", EvidenceIDs: []int64{parked.ReviewLoop.Validation.EvidenceID}, Targets: []string{"execution-continuation"}, EstimatedTokens: 2000, SuccessProbability: 70}}
	if err = core.ResolveReviewGuard(ctx, guard, card.ID, decision); err != nil {
		t.Fatal(err)
	}
	d.host = func(_ context.Context, p dispatchProfile, dir, prompt string, _ bool, s dispatchSession) (dispatchReply, error) {
		calls++
		id, err := s.priorThread()
		if err != nil || id != continueThread || s.dir != sessionDir || dir != checkout || !s.mustResume || !strings.Contains(prompt, "one targeted operational recovery") {
			t.Fatalf("not original targeted session id=%s dir=%s prompt=%q", id, dir, prompt)
		}
		// A failed operational recovery can report a genuine external dependency,
		// but it cannot automatically become a successful technical verdict.
		return dispatchReply{Outcome: "waiting", Summary: "Fixture needs external authorized service"}, nil
	}
	if err = d.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || calls != 5 || got.ColumnID != flow.inbox || got.PendingAcceptance || got.ClaimActive {
		t.Fatalf("unexpected recovery calls=%d card=%+v err=%v", calls, got, err)
	}
}
