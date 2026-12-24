package desktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

// Inject feedback after the first failed approval note has committed but
// before the caller receives its old event cursor. The final parking note
// must supersede that stale baseline, otherwise the already-observed comment
// can immediately wake the same review.
type lateNoteFeedbackCore struct {
	dispatchCore
	approvalFailed bool
	injectedSeq    int64
}

func (c *lateNoteFeedbackCore) AddFencedReviewApproval(context.Context, kanban.Actor, int64, string, int64, int64, string, string, string, bool) (*kanban.CommentWriteResult, error) {
	c.approvalFailed = true
	return nil, errors.New("synthetic approval store failure")
}

func (c *lateNoteFeedbackCore) AddComment(ctx context.Context, actor kanban.Actor, id int64, body string) (*kanban.CommentWriteResult, error) {
	written, err := c.dispatchCore.AddComment(ctx, actor, id, body)
	if err == nil && c.approvalFailed && c.injectedSeq == 0 {
		feedback, e := c.dispatchCore.AddComment(ctx, kanban.Actor{Kind: kanban.ActorAgent, Name: "guardian"}, id, "Feedback after the failed approval note")
		if e != nil {
			return nil, e
		}
		c.injectedSeq = feedback.EventSeq
	}
	return written, err
}

func TestReviewFeedbackRechecksOriginalNativeSession(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("fixture requires Python")
	}
	for _, tc := range []struct {
		name                                                                                                                                                                          string
		pre, repeated, nativeFailure, versionChanged, targetChanged, noSession, canceled, lateFeedback, firstLateFeedback, leaseChanged, lateBaseline, recoveryFails, contextRecovery bool
	}{
		{name: "before_acceptance", pre: true},
		{name: "native_reads_stale_context_and_exits", pre: true, contextRecovery: true},
		{name: "after_acceptance"},
		{name: "second_feedback_stops", pre: true, repeated: true},
		{name: "nonzero_native_exit_stops", pre: true, nativeFailure: true},
		{name: "version_change_keeps_fence", pre: true, versionChanged: true},
		{name: "target_change_keeps_fence", targetChanged: true},
		{name: "no_trusted_session_stops", noSession: true},
		{name: "explicit_cancel_stops", canceled: true},
		{name: "second_feedback_at_approval_stops", lateFeedback: true},
		{name: "first_feedback_at_approval_stops", firstLateFeedback: true},
		{name: "fresh_lease_recovery_failure_is_bounded", firstLateFeedback: true, recoveryFails: true},
		{name: "lease_change_keeps_fence", leaseChanged: true},
		{name: "late_feedback_replaces_old_failure_baseline", firstLateFeedback: true, lateBaseline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, human, board, flow := setupMergeTest(t)
			card, source := newMergeTestCard(t, core, human, board, flow)
			mergeTestCommit(t, source, "test-feature.sh", "test -n fixture\n")
			fixture := t.TempDir()
			t.Setenv("PATH", fixture+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("FEEDBACK_FIXTURE", fixture)
			if tc.firstLateFeedback {
				t.Setenv("FEEDBACK_TIMING", "late")
			} else if tc.pre {
				t.Setenv("FEEDBACK_TIMING", "pre")
			} else {
				t.Setenv("FEEDBACK_TIMING", "post")
			}
			if tc.contextRecovery {
				t.Setenv("FEEDBACK_CONTEXT_RECOVERY", "1")
			} else {
				t.Setenv("FEEDBACK_CONTEXT_RECOVERY", "")
			}
			if tc.recoveryFails {
				t.Setenv("FEEDBACK_RECOVERY_FAIL", "1")
			} else {
				t.Setenv("FEEDBACK_RECOVERY_FAIL", "")
			}
			if tc.repeated {
				t.Setenv("FEEDBACK_REPEAT", "1")
			} else {
				t.Setenv("FEEDBACK_REPEAT", "")
			}
			if tc.nativeFailure {
				t.Setenv("FEEDBACK_NONZERO", "1")
			} else {
				t.Setenv("FEEDBACK_NONZERO", "")
			}
			if tc.noSession {
				t.Setenv("FEEDBACK_NO_SESSION", "1")
			} else {
				t.Setenv("FEEDBACK_NO_SESSION", "")
			}

			const script = `#!/usr/bin/env python3
import os,sys,pathlib,time,json,urllib.request,urllib.error,subprocess
p=pathlib.Path(os.environ["FEEDBACK_FIXTURE"]); args=sys.argv[1:]; prompt=sys.stdin.read()
if "Slate preparation only." in prompt: sys.exit(0)
session=args[args.index("--session-id")+1] if "--session-id" in args else args[args.index("--resume")+1]
url=json.loads(args[args.index("--mcp-config")+1])["mcpServers"]["slate"]["url"]
calls=p/"calls"; first=not calls.exists(); prior=calls.read_text() if not first else ""
with calls.open("a") as f:f.write(session+"\n")
if not first:
 assert "--resume" in args and session==prior.strip() and "REVIEW FEEDBACK RECHECK 1/1" in prompt, prompt
 if os.environ["FEEDBACK_TIMING"]=="late":
  old_url=(p/"old-url").read_text()
  assert old_url!=url, "old receipt endpoint must not be reused"
  try:
   urllib.request.urlopen(urllib.request.Request(old_url,b'{}',{"Content-Type":"application/json"}),timeout=1)
   raise AssertionError("old lease endpoint remains accessible")
  except (OSError,urllib.error.URLError):pass
  assert "Fresh-lease recovery" in prompt and "feedback digest" in prompt and "Important defect found" in prompt,prompt
  if os.environ.get("FEEDBACK_RECOVERY_FAIL"):sys.exit(7)
 else:assert "Accept the rare 20ms case" in prompt,prompt
if first:(p/"old-url").write_text(url)
subprocess.run(["sh","test-feature.sh"],check=True)
def signal(name):
 (p/(name+"-ready")).write_text("yes")
 deadline=time.monotonic()+10
 while not (p/(name+"-go")).exists():
  assert time.monotonic()<deadline,name
  time.sleep(.02)
def submit():
 r=dict(summary="Original review evidence" if first else "Focused review evidence",solution="",evidence="Ran test-feature.sh successfully",risks="",preview="",screenshots=[],tests=[],result=dict(outcome="passed",regression=[dict(kind="file",path="test-feature.sh",reason="")]))
 req=urllib.request.Request(url,json.dumps(dict(jsonrpc="2.0",id=1,method="tools/call",params=dict(name="submit_result",arguments=r))).encode(),{"Content-Type":"application/json","Accept":"application/json, text/event-stream"})
 data=json.load(urllib.request.urlopen(req,timeout=10))["result"]
 return data["structuredContent"]["accepted"]
if first and os.environ["FEEDBACK_TIMING"]=="pre":signal("first")
if first and os.environ.get("FEEDBACK_CONTEXT_RECOVERY"):
 request=urllib.request.Request(url,json.dumps(dict(jsonrpc="2.0",id=1,method="tools/call",params=dict(name="get_task_context",arguments=dict(reason="new instructions or compacted")))).encode(),{"Content-Type":"application/json","Accept":"application/json, text/event-stream"})
 response=json.load(urllib.request.urlopen(request,timeout=10))["result"]
 assert not response.get("isError") and "Accept the rare 20ms case" in json.dumps(response) and "stale" in json.dumps(response),response
 print(json.dumps(dict(type="result",subtype="success",session_id=session,result="native fixture ended after stale read",is_error=False)),flush=True)
 sys.exit(0)
if not first and os.environ.get("FEEDBACK_REPEAT"):signal("second")
accepted=submit()
if first and os.environ["FEEDBACK_TIMING"]=="post":
 assert accepted;signal("first")
elif first and os.environ["FEEDBACK_TIMING"]=="pre" or os.environ.get("FEEDBACK_REPEAT"): assert not accepted
else: assert accepted
if not (first and os.environ.get("FEEDBACK_NO_SESSION")):print(json.dumps(dict(type="result",subtype="success",session_id=session,result="native fixture exit",is_error=False)),flush=True)
if first and os.environ.get("FEEDBACK_NONZERO"):sys.exit(7)
`
			if err := os.WriteFile(filepath.Join(fixture, "claude"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			sessions := t.TempDir()
			var dispatchBackend dispatchCore = core
			var baselineFixture *lateNoteFeedbackCore
			if tc.lateBaseline {
				baselineFixture = &lateNoteFeedbackCore{dispatchCore: core}
				dispatchBackend = baselineFixture
			} else if tc.lateFeedback || tc.firstLateFeedback {
				dispatchBackend = &reviewApprovalFeedbackCore{dispatchCore: core, cardID: card.ID, when: "before-approval"}
			}
			run := dispatchRun{core: dispatchBackend, host: localDispatchHost, structuredReceipts: true, sessions: sessions, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
				return dispatchReply{}, nil
			}}
			job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			var block *dispatchBlock
			result := make(chan error, 1)
			go func() { result <- run.handle(ctx, job, &block) }()
			handshake := func(name string, mutate func()) {
				t.Helper()
				waitDesktopCheck(t, func() bool { _, e := os.Stat(filepath.Join(fixture, name+"-ready")); return e == nil })
				mutate()
				if e := os.WriteFile(filepath.Join(fixture, name+"-go"), []byte("yes"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			mainBefore := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
			if !tc.firstLateFeedback {
				handshake("first", func() {
					if tc.leaseChanged {
						if _, e := core.ReleaseCard(ctx, job.actor(), card.ID); e != nil {
							t.Fatal(e)
						}
					} else if tc.versionChanged {
						description := "Actual card change"
						if _, e := core.UpdateCard(ctx, human, card.ID, kanban.UpdateCardInput{Description: &description}); e != nil {
							t.Fatal(e)
						}
					} else {
						if _, e := core.AddComment(ctx, human, card.ID, "Accept the rare 20ms case"); e != nil {
							t.Fatal(e)
						}
					}
					if tc.targetChanged {
						mergeTestCommit(t, board.ProjectPath, "other.txt", "new target\\n")
					}
					if tc.canceled {
						cancel()
					}

				})
			}
			if tc.repeated {
				handshake("second", func() {
					if _, e := core.AddComment(ctx, human, card.ID, "Another acceptance update"); e != nil {
						t.Fatal(e)
					}
				})
			}
			var err error
			select {
			case err = <-result:
			case <-time.After(20 * time.Second):
				t.Fatal("review did not finish")
			}
			got := mustCard(t, core, card.ID)
			raw, e := os.ReadFile(filepath.Join(fixture, "calls"))
			if e != nil {
				t.Fatal(e)
			}
			calls := strings.Fields(string(raw))
			wantCalls := 2
			if tc.nativeFailure || tc.versionChanged || tc.targetChanged || tc.noSession || tc.canceled || tc.leaseChanged || tc.firstLateFeedback {
				wantCalls = 1
			}
			if len(calls) != wantCalls || (len(calls) == 2 && calls[0] != calls[1]) {
				t.Fatalf("unexpected native sessions: %v; err=%v", calls, err)
			}
			if tc.repeated || tc.nativeFailure || tc.noSession || tc.lateFeedback || tc.firstLateFeedback {
				if !errors.Is(err, errReviewFeedbackUnconfirmed) || block == nil || got.ColumnID != flow.review || got.ClaimActive {
					t.Fatalf("feedback should park without handoff: err=%v block=%+v column=%d claim=%v", err, block, got.ColumnID, got.ClaimActive)
				}
			} else if tc.canceled {
				if !errors.Is(err, context.Canceled) || got.ColumnID != flow.review || got.ClaimActive {
					t.Fatalf("explicit cancel crossed fence: %v %+v", err, got.Card)
				}
			} else if tc.versionChanged || tc.targetChanged || tc.leaseChanged {
				if err == nil || got.ColumnID != flow.review || got.ClaimActive {
					t.Fatalf("changed input crossed fence: %v %+v", err, got.Card)
				}
			} else if err != nil || !got.PendingAcceptance || !got.Done || got.ClaimActive {
				t.Fatalf("focused review should deliver for user acceptance: %v %+v", err, got.Card)
			}
			if tc.firstLateFeedback && !tc.lateBaseline && block.retryAt.IsZero() {
				t.Fatal("verified late feedback must schedule one fresh-lease recovery")
			}
			if (tc.nativeFailure || tc.noSession) && block != nil && !block.retryAt.IsZero() {
				t.Fatal("unsafe native exit must not schedule a recovery")
			}
			if tc.firstLateFeedback && mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != mainBefore {
				t.Fatal("late feedback must not merge")
			}
			if tc.firstLateFeedback && !tc.lateBaseline {
				// Exercise the actual scheduler's fresh-lease selection,
				// then run the native host again with the same thread ID.
				snap, e := core.BoardSnapshot(ctx, board.ID)
				if e != nil {
					t.Fatal(e)
				}
				selected, ok := run.pickDispatchJob([]dispatchBoard{{snapshot: snap, flow: flow}}, dispatchWorkRequest{engineer: job.engineer, profile: job.profile, review: true}, map[int64]int64{}, map[int64]*dispatchBlock{card.ID: block})
				if !ok || selected.feedbackRecovery == nil || selected.feedbackRecovery.releasedVersion != got.Version {
					t.Fatalf("fresh-lease recovery unavailable: %+v", selected)
				}
				var nextBlock *dispatchBlock
				nextErr := run.handle(ctx, selected, &nextBlock)
				next := mustCard(t, core, card.ID)
				again, _ := os.ReadFile(filepath.Join(fixture, "calls"))
				ids := strings.Fields(string(again))
				if len(ids) != 2 || ids[0] != ids[1] {
					t.Fatalf("recovery did not resume exact native once: %v, %v", ids, nextErr)
				}
				if tc.recoveryFails {
					if !errors.Is(nextErr, errReviewFeedbackUnconfirmed) || nextBlock == nil || !nextBlock.retryAt.IsZero() || next.ClaimActive || next.ColumnID != flow.review || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != mainBefore {
						t.Fatalf("failed recovery must park without another retry or merge: %+v %v %+v", next.Card, nextErr, nextBlock)
					}
				} else if nextErr != nil || !next.PendingAcceptance || !next.Done || next.ClaimActive {
					t.Fatalf("fresh independent review did not deliver: %v %+v", nextErr, next.Card)
				}
			}
			if tc.lateBaseline {
				if baselineFixture.injectedSeq == 0 || block.seq <= baselineFixture.injectedSeq || block.supersededBy(baselineFixture.injectedSeq) {
					t.Fatalf("parking retained stale failure baseline: injected=%d block=%+v", baselineFixture.injectedSeq, block)
				}
				newFeedback, e := core.AddComment(t.Context(), human, card.ID, "Genuinely new instructions after parking")
				if e != nil || !block.supersededBy(newFeedback.EventSeq) {
					t.Fatalf("new feedback should unblock: %+v %v", newFeedback, e)
				}
			}
			if !tc.versionChanged {
				var checkpoints int
				var originalSaved bool
				filepath.WalkDir(sessions, func(path string, d os.DirEntry, e error) error {
					if e == nil && d.IsDir() && (strings.HasPrefix(d.Name(), "unaccepted-receipt-") || strings.HasPrefix(d.Name(), "uncommitted-receipt-")) {
						checkpoints++
					}
					if e == nil && d.Name() == "receipt.json" {
						if raw, readErr := os.ReadFile(path); readErr == nil && strings.Contains(string(raw), "Original review evidence") {
							originalSaved = true
						}
					}
					return nil
				})
				if checkpoints == 0 || (tc.firstLateFeedback && !originalSaved) {
					t.Fatal("previous review evidence was not retained")
				}
			}
		})
	}
}

func TestAppendedReviewFeedbackExcludesEditedOrRemovedInstructions(t *testing.T) {
	old := &kanban.CardDetail{
		CardView: &kanban.CardView{Card: &kanban.Card{
			ID: 1, BoardID: 2, ColumnID: 3, Version: 4, ClaimedBy: "reviewer", ClaimEngineerID: 5, Branch: "task", TargetBranch: "main", BaseSHA: "base", Iteration: 1,
		}, ClaimActive: true},
		Comments: []*kanban.Comment{{ID: 1, AuthorKind: "human", Author: "owner", Body: "original acceptance"}},
	}
	makeCurrent := func() *kanban.CardDetail {
		current := *old
		view := *old.CardView
		c := *old.Card
		view.Card = &c
		current.CardView = &view
		current.Comments = []*kanban.Comment{
			{ID: 1, AuthorKind: "human", Author: "owner", Body: "original acceptance"},
			{ID: 2, AuthorKind: "agent", Author: "reviewer", Body: "internal progress"},
			{ID: 3, AuthorKind: "agent", Author: "guardian", Body: "new acceptance"},
		}
		return &current
	}
	got, ok := appendedReviewFeedback(old, makeCurrent(), "reviewer")
	if !ok || len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("unrelated own progress should not change the delta: %+v %v", got, ok)
	}
	for name, mutate := range map[string]func(*kanban.CardDetail){
		"removed":             func(c *kanban.CardDetail) { c.Comments = c.Comments[1:] },
		"edited":              func(c *kanban.CardDetail) { c.Comments[0].Body = "changed acceptance" },
		"author changed":      func(c *kanban.CardDetail) { c.Comments[0].Author = "other" },
		"lease changed":       func(c *kanban.CardDetail) { c.ClaimEngineerID++ },
		"version changed":     func(c *kanban.CardDetail) { c.Version++ },
		"branch changed":      func(c *kanban.CardDetail) { c.Branch = "another" },
		"instruction changed": func(c *kanban.CardDetail) { c.ColumnInstruction = "new instructions" },
	} {
		t.Run(name, func(t *testing.T) {
			current := makeCurrent()
			mutate(current)
			if _, ok := appendedReviewFeedback(old, current, "reviewer"); ok {
				t.Fatal("invalid input qualified for same-session review recheck")
			}
		})
	}
}

func TestReviewFeedbackRecoveryRejectsStaleClaimAndAuthority(t *testing.T) {
	old := &kanban.CardDetail{
		CardView: &kanban.CardView{Card: &kanban.Card{ID: 1, BoardID: 2, ColumnID: 3, Version: 4, ClaimedBy: "reviewer", ClaimEngineerID: 5, Branch: "task", TargetBranch: "main", BaseSHA: "base", Iteration: 1}, ClaimActive: true},
		Comments: []*kanban.Comment{{ID: 1, AuthorKind: "human", Author: "owner", Body: "original acceptance"}},
	}
	session := dispatchSession{dir: t.TempDir(), structuredReceipt: true}
	const native = "11111111-2222-4333-8444-555555555555"
	if err := session.rememberThread(native); err != nil {
		t.Fatal(err)
	}
	profile := testDispatchProfile("claude")
	job := dispatchJob{review: true, profile: profile, engineer: kanban.Engineer{ID: 5, RoleID: 7, Name: "reviewer", Kind: kanban.EngineerReview}}
	clone := func(from *kanban.CardDetail) *kanban.CardDetail {
		next := *from
		v := *from.CardView
		c := *from.Card
		v.Card = &c
		next.CardView = &v
		next.Comments = append([]*kanban.Comment{}, from.Comments...)
		return &next
	}
	latest := clone(old)
	latest.Comments = append(latest.Comments, &kanban.Comment{ID: 2, AuthorKind: "agent", Author: "guardian", Body: "new feedback"})
	refs := reviewFeedbackRefs{"branch", "target"}
	ticket := newReviewFeedbackRecovery(job, old, latest, refs, session, profile)
	if ticket == nil {
		t.Fatal("expected strict append-only recovery")
	}
	ticket.releasedVersion = 5
	current := clone(latest)
	current.Version = 6
	if !ticket.validClaim(job, current, profile, session, refs) {
		t.Fatal("valid new lease rejected")
	}
	for name, mutate := range map[string]func(*kanban.CardDetail){
		"old lease":           func(c *kanban.CardDetail) { c.Version = 4 },
		"intervening version": func(c *kanban.CardDetail) { c.Version = 7 },
		"lease lost":          func(c *kanban.CardDetail) { c.ClaimActive = false },
		"wrong claimant":      func(c *kanban.CardDetail) { c.ClaimEngineerID++ },
		"new feedback": func(c *kanban.CardDetail) {
			c.Comments = append(c.Comments, &kanban.Comment{ID: 3, AuthorKind: "human", Author: "owner", Body: "third instruction"})
		},
		"changed requirements":    func(c *kanban.CardDetail) { c.Description = "new requirements" },
		"different evidence type": func(c *kanban.CardDetail) { c.EvidenceType = "ui" },
	} {
		c := clone(current)
		mutate(c)
		if ticket.validClaim(job, c, profile, session, refs) {
			t.Errorf("%s accepted", name)
		}
	}
	peer := job
	peer.engineer.ID, peer.engineer.Name = 9, "same role peer"
	peerCard := clone(current)
	peerCard.ClaimEngineerID, peerCard.ClaimedBy = peer.engineer.ID, peer.engineer.Name
	if !ticket.validClaim(peer, peerCard, profile, session, refs) || !strings.Contains(ticket.prompt(peer, peerCard), "same role peer") {
		t.Fatal("equivalent role new lease failed")
	}
	other := job
	other.engineer.RoleID++
	if ticket.validClaim(other, current, profile, session, refs) {
		t.Fatal("cross-role recovery accepted")
	}
	otherHost := profile
	otherHost.Model = "different"
	if ticket.validClaim(job, current, otherHost, session, refs) {
		t.Fatal("cross-model recovery accepted")
	}
	if ticket.validClaim(job, current, profile, dispatchSession{dir: t.TempDir()}, refs) {
		t.Fatal("missing native recovery accepted")
	}
	if ticket.validClaim(job, current, profile, session, reviewFeedbackRefs{"different", "target"}) {
		t.Fatal("changed Git refs accepted")
	}
	job.feedbackRecovery = ticket
	if newReviewFeedbackRecovery(job, old, latest, refs, session, profile) != nil {
		t.Fatal("another ticket issued after prior recovery")
	}
}
