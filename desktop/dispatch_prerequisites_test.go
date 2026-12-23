package desktop

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

func TestReviewPrerequisites(t *testing.T) {
	for _, resume := range []string{"review", "development"} {
		t.Run(resume, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := setupMergeTest(t)
			base := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
			a, dir := newMergeTestCard(t, core, human, board, flow)
			head := mergeTestCommit(t, dir, "feature", "candidate")
			old := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "old", ColumnID: flow.done})
			b := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "protocol", ColumnID: flow.inbox})
			cycle := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "loop", ColumnID: flow.todo, WaitsOn: []int64{a.ID}})
			other, err := core.CreateBoard(ctx, human, kanban.CreateBoardInput{Name: "Other", Slug: "OTHER"})
			if err != nil {
				t.Fatal(err)
			}
			foreign := createContextCard(t, core, human, other.ID, kanban.CreateCardInput{Title: "protocol"})
			ids := []int64{old.ID}
			if _, err := core.UpdateCard(ctx, human, a.ID, kanban.UpdateCardInput{WaitsOn: &ids}); err != nil {
				t.Fatal(err)
			}
			job := dispatchJob{id: a.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
			run := dispatchRun{core: core, sessions: t.TempDir(), host: func(run context.Context, _ dispatchProfile, _, prompt string, ro bool, s dispatchSession) (dispatchReply, error) {
				if ro {
					return dispatchReply{}, nil
				}
				if s.reviewURL == "" || !strings.Contains(prompt, "defer_review") {
					t.Fatal("no review capability")
				}
				if err := dispatchToolForTest(s.reviewURL, "search_cards", map[string]any{"keywords": []string{"protocol"}}); err != nil {
					t.Fatal(err)
				}
				in := kanban.ReviewDeferral{Reason: "Missing protocol contract prevents validating the response", Resume: resume, Existing: []int64{b.ID, cycle.ID}, Create: []kanban.ReviewPrerequisite{{Title: "adapter", Description: "Implement the typed adapter.\n- [ ] Submit valid JSON and verify a typed response."}, {Title: "schema", Description: "Define required payload fields.\n- [ ] Submit an empty payload and verify HTTP 400."}}}
				if err := dispatchToolForTest(s.reviewURL, "defer_review", in); err == nil {
					t.Fatal("cycle accepted")
				}
				if mustCard(t, core, b.ID).ColumnID != flow.inbox {
					t.Fatal("failed deferral moved inbox prerequisite")
				}
				for _, bad := range []int64{foreign.ID, a.ID, old.ID} {
					in.Existing = []int64{bad}
					if err := dispatchToolForTest(s.reviewURL, "defer_review", in); err == nil {
						t.Fatalf("accepted invalid prerequisite %d", bad)
					}
				}
				in.Existing = []int64{b.ID, b.ID}
				in.Create = append(in.Create, kanban.ReviewPrerequisite{Title: "Protocol", Description: "duplicate title"})
				if err := dispatchToolForTest(s.reviewURL, "defer_review", in); err != nil {
					t.Fatal(err)
				}
				select {
				case <-run.Done():
				case <-time.After(2 * time.Second):
					t.Fatal("review still running")
				}
				return dispatchReply{Outcome: "passed", Summary: "must ignore"}, nil
			}}
			var block *dispatchBlock
			if err := run.handle(ctx, job, &block); err != nil || block != nil {
				t.Fatal(err, block)
			}
			if mustCard(t, core, b.ID).ColumnID != flow.todo {
				t.Fatal("reused prerequisite stayed in inbox")
			}
			got := mustCard(t, core, a.ID)
			col := flow.review
			if resume == "development" {
				col = flow.dev
			}
			if got.ColumnID != col || got.ClaimActive || !got.Waiting || len(got.WaitsOn) != 4 || got.WaitsOn[0] != old.ID || got.WaitsOn[1] != b.ID || !strings.Contains(lastDesktopComment(got), b.Key) || !strings.Contains(lastDesktopComment(got), "Missing protocol") {
				t.Fatal(got.Card, lastDesktopComment(got))
			}
			if mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != base || mergeTestGit(t, dir, "rev-parse", "HEAD") != head {
				t.Fatal("unexpected merge or lost worktree")
			}
			snapshot, err := core.BoardSnapshot(ctx, board.ID)
			if err != nil || len(snapshot.Cards) != 6 {
				t.Fatal("duplicate/orphan todos", err, len(snapshot.Cards))
			}
			resumed := make(chan struct{}, 1)
			if resume == "review" {
				worker := &dispatchRun{core: core, config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{job.engineer.ID: "claude"})}, update: func(int64, engineerStatus) {}, sessions: t.TempDir(), host: func(ctx context.Context, _ dispatchProfile, _, _ string, _ bool, _ dispatchSession) (dispatchReply, error) {
					select {
					case resumed <- struct{}{}:
					default:
					}
					<-ctx.Done()
					return dispatchReply{}, ctx.Err()
				}}
				startDispatchRunFixture(t, worker)
			}
			for _, id := range got.WaitsOn[1:] {
				current := mustCard(t, core, a.ID)
				if !current.Waiting || current.ClaimActive {
					t.Fatal("started before all dependencies", id)
				}
				for _, eng := range []*kanban.Engineer{board.Engineers[0], board.Engineers[2]} {
					if _, err := core.ClaimCard(ctx, job.actor(), a.ID, kanban.ClaimCardInput{EngineerID: eng.ID, DesktopDispatch: true}); !errors.Is(err, kanban.ErrCardWaiting) {
						t.Fatal("premature claim", id, err)
					}
				}
				if resume == "review" && id == got.WaitsOn[len(got.WaitsOn)-1] {
					entered := make(chan struct{}, 1)
					dev := board.Engineers[0].ID
					worker := &dispatchRun{core: core, config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{dev: "codex"})}, update: func(int64, engineerStatus) {}, sessions: t.TempDir(),
						prepareHost: func(ctx context.Context, _ dispatchProfile, _, _ string, _ bool, _ dispatchSession) (dispatchReply, error) {
							entered <- struct{}{}
							<-ctx.Done()
							return dispatchReply{}, ctx.Err()
						},
						host: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
							return dispatchReply{}, errHostConnectivity
						},
					}
					stop := startDispatchRunFixture(t, worker)
					select {
					case <-entered:
						claimed := mustCard(t, core, id)
						if !claimed.ClaimActive || claimed.ClaimEngineerID != dev || claimed.Title != "schema" || !mustCard(t, core, a.ID).Waiting {
							t.Fatal(claimed.Card)
						}
					case <-time.After(10 * time.Second):
						t.Fatal("new prerequisite not picked up")
					}
					stop()
				}
				if _, err := core.MoveCard(ctx, human, id, kanban.MoveCardInput{ColumnID: flow.done}); err != nil {
					t.Fatal(err)
				}
			}
			if resume == "review" {
				select {
				case <-resumed:
				case <-time.After(10 * time.Second):
					t.Fatal("last delivery failed to wake scheduler")
				}
			}
			if mustCard(t, core, a.ID).Waiting {
				t.Fatal("still waiting")
			}
		})
	}
}

func TestReviewPrerequisiteRevocation(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	a, _ := newMergeTestCard(t, core, human, board, flow)
	job := dispatchJob{id: a.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	held, err := core.ClaimCard(ctx, job.actor(), a.ID, kanban.ClaimCardInput{EngineerID: job.engineer.ID, DesktopDispatch: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.ReleaseCard(ctx, human, a.ID); err != nil {
		t.Fatal(err)
	}
	_, err = core.DeferReview(ctx, job.actor(), held, flow.inbox, flow.todo, flow.dev, kanban.ReviewDeferral{Resume: "review", Reason: "Missing schema", Create: []kanban.ReviewPrerequisite{{Title: "schema", Description: "Contract tests"}}})
	if !errors.Is(err, kanban.ErrNotHolder) {
		t.Fatal(err)
	}
	got := mustCard(t, core, a.ID)
	snap, err := core.BoardSnapshot(ctx, board.ID)
	if err != nil || len(snap.Cards) != 1 || len(got.Comments) != 0 || got.ClaimActive || got.AutoClaimAfter == 0 {
		t.Fatal("revocation overwritten", err, got.Card)
	}
}
