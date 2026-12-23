package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

// Replay only a synthetic version of the actual response shape. All state
// transitions, claims, independent review, Git integration and dependency
// unlocking use the real desktop scheduler and core.
func TestDesktopDispatchReworkPunctuationCompletesWorkflow(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Synthetic file", ColumnID: flow.todo})
	if err != nil {
		t.Fatal(err)
	}
	dependent, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Dependent fixture", ColumnID: flow.todo, WaitsOn: []int64{card.ID}, HumanOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	var devCalls, reviewCalls atomic.Int32
	host := func(_ context.Context, profile dispatchProfile, dir, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		}
		if profile.Host == "pi" {
			if reviewCalls.Add(1) == 1 {
				return dispatchReply{Outcome: "failed", Summary: "- [ ] R1-01 阻塞 修复边界\n- [ ] R1-02 阻塞 补齐回归\nSlate return: defect"}, nil
			}
			b, err := os.ReadFile(filepath.Join(dir, "feature.txt"))
			if err != nil || string(b) != "fixed\n" {
				return dispatchReply{}, errors.New("review did not see repaired fixture")
			}
			return dispatchReply{Outcome: "passed", Summary: "Independent fixture evidence", Items: "Regression N/A: text fixture only"}, nil
		}
		content := "initial\n"
		summary := "Initial implementation"
		if devCalls.Add(1) > 1 {
			content = "fixed\n"
			summary = "- [x] R1-01（评论 ID 42）：修复边界后的断言通过。\n- [x] R1-02（评论 ID 42）：新回归验证通过。"
		}
		if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte(content), 0o600); err != nil {
			return dispatchReply{}, err
		}
		return dispatchReply{Outcome: outcomeReady, Summary: summary, Items: "- [x] Implementation"}, nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	run := dispatchRun{core: core, config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex", board.Engineers[2].ID: "pi"})}, installed: testInstalledHosts, host: host, sessions: t.TempDir(), update: func(int64, engineerStatus) {}}
	go func() { run.run(runCtx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	waitDesktopCheck(t, func() bool {
		got, err := core.GetCardDetail(ctx, card.ID)
		return err == nil && got.Done && got.PendingAcceptance && !got.ClaimActive
	})
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.done || len(got.MergedCommits) != 1 || devCalls.Load() != 2 || reviewCalls.Load() != 2 || strings.Count(got.Description, "## Task items") != 1 {
		t.Fatalf("workflow failed: card=%+v dev=%d review=%d err=%v", got, devCalls.Load(), reviewCalls.Load(), err)
	}
	next, err := core.GetCardDetail(ctx, dependent.ID)
	if err != nil || next.Waiting {
		t.Fatalf("dependent still waiting: %+v %v", next, err)
	}
	if b, err := os.ReadFile(filepath.Join(board.ProjectPath, "feature.txt")); err != nil || string(b) != "fixed\n" {
		t.Fatalf("real Git integration missing final result: %q %v", b, err)
	}
	for _, c := range got.Comments {
		if c.AuthorKind == string(kanban.ActorHuman) {
			t.Fatal("workflow required human intervention")
		}
	}
}

func TestDesktopDispatchInvalidReworkReportsReason(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "initial\n")
	run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
	run.host = func(_ context.Context, profile dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		}
		if profile.Host == "pi" {
			return dispatchReply{Outcome: "failed", Summary: "- [ ] R1-01 阻塞 补齐边界证据\nSlate return: defect"}, nil
		}
		if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("fixed"), 0o600); err != nil {
			return dispatchReply{}, err
		}
		return dispatchReply{Outcome: outcomeReady, Summary: "No numbered evidence", Items: "- [x] Implementation"}, nil
	}
	review := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, review, nil); err != nil {
		t.Fatal(err)
	}
	before, err := core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	dev := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, dev, nil); !errors.Is(err, kanban.ErrInvalidInput) {
		t.Fatalf("must reject missing rework evidence: %v", err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.dev || got.ClaimActive || got.Description != before.Description || !strings.Contains(lastDesktopComment(got), "R1-01") {
		t.Fatalf("failure must be visible without pretending completion: card=%+v err=%v", got, err)
	}
}

// An outside agent assigned by the owner may add actionable feedback. The
// blocked worker's own notices must never trigger another execution.
func TestDesktopDispatchExternalAgentFeedbackUnblocksOnce(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Paused fixture", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	blocked := make(chan struct{})
	restarted := make(chan struct{})
	run := dispatchRun{
		core: core, sessions: t.TempDir(), installed: testInstalledHosts,
		config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})},
		update: func(_ int64, status engineerStatus) {
			if status.State == "blocked" && attempts.Load() == 1 {
				select {
				case <-blocked:
				default:
					close(blocked)
				}
			}
		},
		host: func(ctx context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if readOnly {
				return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
			}
			if attempts.Add(1) == 1 {
				return dispatchReply{Outcome: "blocked", Summary: "Missing a decision"}, nil
			}
			close(restarted)
			<-ctx.Done()
			return dispatchReply{}, ctx.Err()
		},
	}
	startDispatchRunFixture(t, &run)
	waitDispatchSignal(t, blocked, "synthetic card did not block")
	own := kanban.Actor{Kind: kanban.ActorAgent, Name: board.Engineers[0].Name}
	if _, err := core.AddComment(ctx, own, card.ID, "Worker status only"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-restarted:
		t.Fatal("blocked worker woke itself")
	case <-time.After(150 * time.Millisecond):
	}
	coordinator := kanban.Actor{Kind: kanban.ActorAgent, Name: "coordinator"}
	if _, err := core.AddComment(ctx, coordinator, card.ID, "Approved clarification: use existing input size."); err != nil {
		t.Fatal(err)
	}
	waitDispatchSignal(t, restarted, "external agent clarification was ignored")
	if attempts.Load() != 2 {
		t.Fatalf("unexpected attempts %d", attempts.Load())
	}
}

// Feedback from another coordinator can race with the worker's completion
// notification. The scheduler must retain it without treating its own notices
// as new input.
func TestDesktopDispatchExternalFeedbackBeforeCompletion(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Race fixture", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	const coordinator = "coordinator"
	observed := &dispatchObservedCore{dispatchCore: core, seen: make(chan struct{}), match: func(ev *kanban.Event) bool {
		return ev.CardID == card.ID && ev.Type == kanban.EventCommentAdded && ev.ActorKind == string(kanban.ActorAgent) && ev.Actor == coordinator
	}}
	deliver, blocked, restarted := make(chan struct{}), make(chan struct{}), make(chan struct{})
	observed.allowRead = deliver
	var attempts atomic.Int32
	run := dispatchRun{
		core: observed, sessions: t.TempDir(), installed: testInstalledHosts,
		config: dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})},
		update: func(_ int64, status engineerStatus) {
			if status.State == "blocked" && attempts.Load() == 1 {
				select {
				case <-blocked:
				default:
					close(blocked)
				}
				select {
				case <-observed.seen:
				case <-ctx.Done():
				}
			}
		},
		host: func(ctx context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if readOnly {
				return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
			}
			if attempts.Add(1) == 1 {
				return dispatchReply{Outcome: "blocked", Summary: "Missing input"}, nil
			}
			close(restarted)
			<-ctx.Done()
			return dispatchReply{}, ctx.Err()
		},
	}
	startDispatchRunFixture(t, &run)
	waitDispatchSignal(t, blocked, "worker did not block")
	if _, err := core.AddComment(ctx, kanban.Actor{Kind: kanban.ActorAgent, Name: coordinator}, card.ID, "New approved task information"); err != nil {
		t.Fatal(err)
	}
	close(deliver)
	waitDispatchSignal(t, restarted, "external feedback lost before completion")
}

func TestDeliveredTaskItemsPreserveManualChecklistAcrossRework(t *testing.T) {
	original := "User description\n\n## 任务项\n\n- [x] Manual checklist"
	first := withDeliveredTaskItems(original, "任务项", "- [x] Generated first")
	if !strings.HasPrefix(first, original) || !strings.Contains(first, "Generated first") {
		t.Fatalf("manual checklist was lost: %q", first)
	}
	second := withDeliveredTaskItems(first, "Task items", "- [x] Generated second")
	if !strings.HasPrefix(second, original) || strings.Contains(second, "Generated first") || strings.Count(second, "Generated second") != 1 {
		t.Fatalf("generated section stacked or language switch lost manual data: %q", second)
	}
}

// Inject the external feedback inside either the worker's failure note or the
// atomic handoff call, after the last ordinary card read.
type dispatchFeedbackRaceCore struct {
	dispatchCore
	cardID   int64
	at       string
	injected atomic.Bool
}

const fixtureFeedback = "Coordinator clarification: use existing input length."

func (c *dispatchFeedbackRaceCore) feedback(ctx context.Context, id int64) error {
	if id != c.cardID || c.injected.Swap(true) {
		return nil
	}
	_, err := c.dispatchCore.AddComment(ctx, kanban.Actor{Kind: kanban.ActorAgent, Name: "coordinator"}, id, fixtureFeedback)
	return err
}
func (c *dispatchFeedbackRaceCore) AddComment(ctx context.Context, actor kanban.Actor, id int64, body string) (*kanban.CommentWriteResult, error) {
	if c.at == "failure-note" && strings.Contains(body, "fixture blocker") {
		if err := c.feedback(ctx, id); err != nil {
			return nil, err
		}
	}
	return c.dispatchCore.AddComment(ctx, actor, id, body)
}
func (c *dispatchFeedbackRaceCore) FinishCardWithExt(ctx context.Context, actor kanban.Actor, id int64, input kanban.FinishCardInput, ext string) (*kanban.CardDetail, error) {
	if c.at == "handoff" && input.Description != nil {
		if err := c.feedback(ctx, id); err != nil {
			return nil, err
		}
	}
	return c.dispatchCore.FinishCardWithExt(ctx, actor, id, input, ext)
}

func TestDesktopDispatchExternalFeedbackDuringFormalExecution(t *testing.T) {
	for _, when := range []string{"host-blocked", "failure-note", "handoff"} {
		t.Run(when, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := newDispatchTestBoard(t)
			card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "External feedback race", ColumnID: flow.dev})
			if err != nil {
				t.Fatal(err)
			}
			wrapped := &dispatchFeedbackRaceCore{dispatchCore: core, cardID: card.ID, at: when}
			var attempts atomic.Int32
			startDispatchFixture(t, wrapped, board, func(ctx context.Context, _ dispatchProfile, dir, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
				if readOnly {
					return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
				}
				if attempts.Add(1) == 1 {
					if err := os.WriteFile(filepath.Join(dir, "first.txt"), []byte("first"), 0600); err != nil {
						return dispatchReply{}, err
					}
					if when == "host-blocked" {
						if err := wrapped.feedback(ctx, card.ID); err != nil {
							return dispatchReply{}, err
						}
					}
					if when != "handoff" {
						return dispatchReply{Outcome: "blocked", Summary: "fixture blocker"}, nil
					}
					return dispatchReply{Outcome: outcomeReady, Summary: "First ready", Items: "- [x] First"}, nil
				}
				if !strings.Contains(prompt, fixtureFeedback) {
					return dispatchReply{}, errors.New("second prompt missed feedback")
				}
				if data, err := os.ReadFile(filepath.Join(dir, "first.txt")); err != nil || string(data) != "first" {
					return dispatchReply{}, errors.New("first work not preserved")
				}
				if err := os.WriteFile(filepath.Join(dir, "second.txt"), []byte("second"), 0600); err != nil {
					return dispatchReply{}, err
				}
				return dispatchReply{Outcome: outcomeReady, Summary: "Implemented coordinator clarification", Items: "- [x] Complete"}, nil
			})
			waitDesktopCheck(t, func() bool {
				got, err := core.GetCardDetail(ctx, card.ID)
				return err == nil && got.ColumnID == flow.review && !got.ClaimActive
			})
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil || attempts.Load() != 2 || !wrapped.injected.Load() {
				t.Fatalf("unexpected dispatch count/feedback: %d %v %v", attempts.Load(), wrapped.injected.Load(), err)
			}
			if files, err := gitOutput(ctx, board.ProjectPath, "ls-tree", "-r", "--name-only", got.Branch); err != nil || files != "first.txt\nsecond.txt" {
				t.Fatalf("both rounds must be preserved: %q %v", files, err)
			}
		})
	}
}

func TestDesktopDispatchReworkFormatCorrectionRetries(t *testing.T) {
	for _, scenario := range []string{"two-invalid-then-good", "exhausted", "blocked"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := setupMergeTest(t)
			card, source := newMergeTestCard(t, core, human, board, flow)
			mergeTestCommit(t, source, "feature.txt", "initial\n")
			reviewRun := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, _, _ string, ro bool, _ dispatchSession) (dispatchReply, error) {
				if ro {
					return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
				}
				return dispatchReply{Outcome: "failed", Summary: "- [ ] R1-01 阻塞 补齐边界证据\nSlate return: defect"}, nil
			}}
			review := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
			if err := reviewRun.handle(ctx, review, nil); err != nil {
				t.Fatal(err)
			}
			before, err := core.GetCardDetail(ctx, card.ID)
			if err != nil {
				t.Fatal(err)
			}
			var attempts atomic.Int32
			var firstSession string
			run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, dir, prompt string, ro bool, session dispatchSession) (dispatchReply, error) {
				if ro {
					return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
				}
				n := attempts.Add(1)
				if n == 1 {
					firstSession = session.dir
					if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("fixed\n"), 0600); err != nil {
						return dispatchReply{}, err
					}
				} else {
					if session.dir != firstSession || !strings.Contains(prompt, "replies") || !strings.Contains(prompt, "FORMAT CORRECTION") || !session.receiptOnly {
						return dispatchReply{}, errors.New("missing same-session correction instructions")
					}
					if scenario == "blocked" {
						return dispatchReply{Outcome: "blocked", Summary: "Unable to verify actual boundary evidence"}, nil
					}
				}
				if scenario == "two-invalid-then-good" && n == 3 {
					return dispatchReply{Outcome: outcomeReady, Summary: "Verified boundary regression passes", Items: "- [x] Implementation", Replies: []kanban.ReworkItem{{ID: "R1-01", Text: "Verified boundary regression passes"}}, DeliveryScope: &kanban.DeliveryScope{Kind: "full"}}, nil
				}
				if scenario == "two-invalid-then-good" && n == 1 {
					return parseDispatchReply([]byte(`{"outcome":"ready","summary":"verified","items":"- [x] Implementation","replies":"R1-01","delivery_scope":{"kind":"full"}}`))
				}
				if n%2 == 0 {
					return dispatchReply{Outcome: outcomeReady, Summary: "Verified evidence for user", Items: "- [x] Implementation", Replies: []kanban.ReworkItem{{ID: "R1-01", Text: "（评论 ID 42）"}}, DeliveryScope: &kanban.DeliveryScope{Kind: "full"}}, nil
				}
				return dispatchReply{Outcome: outcomeReady, Summary: "Wrongly formatted evidence", Items: "- [x] Implementation"}, nil
			}}
			dev := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			// Exercise the actual dispatcher and worker, not a parser-only unit.
			if scenario == "two-invalid-then-good" {
				run.config = dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})}
				run.installed = testInstalledHosts
				run.update = func(int64, engineerStatus) {}
				startDispatchRunFixture(t, &run)
				waitDesktopCheck(t, func() bool {
					d, err := core.GetCardDetail(ctx, card.ID)
					return err == nil && d.ColumnID == flow.review && !d.ClaimActive
				})
			} else {
				err = run.handle(ctx, dev, nil)
				if scenario == "blocked" && !errors.Is(err, errDispatchBlocked) {
					t.Fatalf("expected genuine blocked: %v", err)
				}
				if scenario == "exhausted" && !errors.Is(err, kanban.ErrInvalidInput) {
					t.Fatalf("expected concrete rework rejection: %v", err)
				}
			}
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "two-invalid-then-good":
				if attempts.Load() != 3 || got.ColumnID != flow.review || strings.Count(got.Description, "## Task items") != 1 || got.DeliveryScope == nil || got.DeliveryScope.Kind != "full" || !strings.Contains(lastDesktopComment(got), "- [x] R1-01 Verified boundary regression passes") {
					t.Fatalf("correction did not hand off once: attempts=%d col=%d description=%q", attempts.Load(), got.ColumnID, got.Description)
				}
			case "exhausted":
				if attempts.Load() != 4 || got.ColumnID != flow.dev || got.ClaimActive || got.Description != before.Description || !strings.Contains(lastDesktopComment(got), "R1-01") || !strings.Contains(lastDesktopComment(got), "format corrections: 3/3") {
					t.Fatalf("invalid result must stop visibly: attempts=%d comment=%q", attempts.Load(), lastDesktopComment(got))
				}
			case "blocked":
				if attempts.Load() != 2 || got.ColumnID != flow.dev || got.ClaimActive || !strings.Contains(lastDesktopComment(got), "Unable to verify") {
					t.Fatalf("genuine blocked outcome lost: attempts=%d comment=%q", attempts.Load(), lastDesktopComment(got))
				}
			}
		})
	}
}
