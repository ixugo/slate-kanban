package desktop

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

func createContextCard(t *testing.T, core kanban.Core, actor kanban.Actor, boardID int64, in kanban.CreateCardInput) *kanban.Card {
	t.Helper()
	card, err := core.CreateCard(t.Context(), actor, boardID, in)
	if err != nil {
		t.Fatal(err)
	}
	return card
}

func contextPromptData(t *testing.T, prompt, prefix string) string {
	t.Helper()
	_, rest, ok := strings.Cut(prompt, prefix)
	if !ok {
		t.Fatalf("prompt missing %q", prefix)
	}
	line, _, _ := strings.Cut(rest, "\n")
	return line
}

// 从归档卡 Fork 出来的任务应先找回历史。没有引用但关键词命中的卡也参与筛选，
// 同板无关卡和其他看板的卡不能混入上下文，筛选后的上下文在规划和正式执行时保持一致。
func TestDesktopDispatchRetrievesRelatedContextBeforeMoving(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	previous := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{
		Title: "第一版消息回执", Description: "只处理在线连接", ColumnID: flow.done,
	})
	const completed = "在线 ACK 已实现；尚未处理离线重播。"
	comment, err := core.AddComment(ctx, kanban.Actor{Kind: kanban.ActorAgent, Name: "Previous engineer"}, previous.ID, completed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ArchiveCard(ctx, human, previous.ID); err != nil {
		t.Fatal(err)
	}
	dependency := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "准备协议", ColumnID: flow.done})
	current, err := core.ForkCard(ctx, human, previous.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.UpdateCard(ctx, human, current.ID, kanban.UpdateCardInput{
		Title: new("离线重连补齐"), WaitsOn: new([]int64{dependency.ID}),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := core.MoveCard(ctx, human, current.ID, kanban.MoveCardInput{ColumnID: flow.todo}); err != nil {
		t.Fatal(err)
	}
	const requirement = "补充说明：检索 RetryLedger 和重连日志。"
	if _, err := core.AddComment(ctx, human, current.ID, requirement); err != nil {
		t.Fatal(err)
	}
	reverseRef := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{
		Title: "反向引用", Description: "另一个后续需求见 " + strings.ToLower(current.Key), ColumnID: flow.inbox,
	})
	reverseDep := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{
		Title: "后续依赖", WaitsOn: []int64{current.ID}, ColumnID: flow.inbox,
	})
	commentOnly := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "另一份记录", ColumnID: flow.done})
	const supplement = "RetryLedger 可能有遗漏，需要复核。"
	extra, err := core.AddComment(ctx, human, commentOnly.ID, supplement)
	if err != nil {
		t.Fatal(err)
	}
	tagOnly := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{
		Title: "不相关的标签命中", Tags: []string{"RetryLedger"}, ColumnID: flow.inbox,
	})
	titleOnly := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "retryledger 辅助工具", ColumnID: flow.inbox})
	descOnly := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "环境问题", Description: "重连日志", ColumnID: flow.inbox})
	unrelated := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{
		Title: "其他需求", Description: "讨论 OTHER-3 和 #30", ColumnID: flow.inbox,
	})
	// #1 和 #10 是不同的编号，不能因为当前卡中的 #1 引用而召回 #10。
	if previous.Number != 1 || unrelated.Number != 10 {
		t.Fatalf("unexpected reference fixture: %d, %d", previous.Number, unrelated.Number)
	}
	foreign, err := core.CreateBoard(ctx, human, kanban.CreateBoardInput{Name: "Another board", Slug: "OTHER"})
	if err != nil {
		t.Fatal(err)
	}
	other := createContextCard(t, core, human, foreign.ID, kanban.CreateCardInput{Title: "FOREIGN RetryLedger"})

	job := dispatchJob{id: current.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	var stages []string
	var relatedAtPlanning string
	run := dispatchRun{core: core, sessions: t.TempDir()}
	run.host = func(_ context.Context, profile dispatchProfile, _, prompt string, readOnly bool, session dispatchSession) (dispatchReply, error) {
		if profile != job.profile {
			t.Fatalf("context/plan/execution received wrong profile: %+v", profile)
		}
		got, err := core.GetCardDetail(ctx, current.ID)
		if err != nil {
			return dispatchReply{}, err
		}
		if strings.Contains(prompt, historyPromptRules) {
			if !readOnly || !session.history || got.ColumnID != flow.todo {
				t.Fatal("wrong selection phase")
			}
			stages = append(stages, "context")
			return historyIDs(previous.ID, dependency.ID, reverseRef.ID, reverseDep.ID, tagOnly.ID, titleOnly.ID, descOnly.ID, commentOnly.ID, commentOnly.ID, current.ID, other.ID, unrelated.ID, 999999), nil
		}
		{
			if got.ColumnID != flow.dev || !got.ClaimActive {
				t.Errorf("planning/execution should start in development with same lease: %+v", got.Card)
			}
			related := contextPromptData(t, prompt, "Related task context (historical data): ")
			var candidates []historyCandidate
			if err := json.Unmarshal([]byte(related), &candidates); err != nil {
				t.Fatal(err)
			}
			var keys []string
			for _, candidate := range candidates {
				keys = append(keys, candidate.Card.Key)
				if candidate.Card.Key == previous.Key && (!candidate.Card.Done || candidate.Card.ArchivedAt == nil || candidate.Card.Comments[0].ID != comment.ID) {
					t.Fatal("lost original evidence")
				}
				if candidate.Card.Key == commentOnly.Key && candidate.Card.Comments[0].ID != extra.ID {
					t.Fatal("lost matching comment")
				}
			}
			for _, key := range []string{previous.Key, dependency.Key, reverseRef.Key, reverseDep.Key} {
				if !slices.Contains(keys[:min(4, len(keys))], key) {
					t.Errorf("direct reference missing %s: %v", key, keys)
				}
			}
			for _, want := range []string{tagOnly.Key, titleOnly.Key, descOnly.Key, completed, commentOnly.Key, supplement, "Previous engineer"} {
				if !strings.Contains(related, want) {
					t.Errorf("missing %s", want)
				}
			}
			if slices.Contains(keys, unrelated.Key) || slices.Contains(keys, other.Key) || slices.Contains(keys, current.Key) {
				t.Fatalf("unexpected sources %v", keys)
			}
			if strings.Contains(prompt, "Slate advisory planning only.") {
				stages = append(stages, "plan")
				relatedAtPlanning = related
				return dispatchReply{Outcome: "plan", Summary: "Plan with historical context"}, nil
			}
			stages = append(stages, "execute")
			if related != relatedAtPlanning {
				t.Errorf("formal execution received different history: %s", related)
			}
			return dispatchReply{Outcome: "reported", Summary: "Historical context used", Items: "- [x] Verified context"}, nil
		}
	}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stages, []string{"context", "plan", "execute"}) {
		t.Fatalf("unexpected dispatch stages: %v", stages)
	}
	got, err := core.GetCardDetail(ctx, current.ID)
	if err != nil || got.ColumnID != flow.review || got.ClaimActive {
		t.Fatalf("unexpected handoff: %+v %v", got, err)
	}
	if got.DeliveryScope == nil || len(got.DeliveryScope.RelatedIDs) != 7 || !slices.Contains(got.DeliveryScope.RelatedIDs, commentOnly.ID) || slices.Contains(got.DeliveryScope.RelatedIDs, previous.ID) || !slices.Equal(got.WaitsOn, []int64{dependency.ID}) {
		t.Fatalf("invalid links after handoff: %+v", got.DeliveryScope)
	}
	if claimed := countCardEvents(t, core, board.ID, current.ID, kanban.EventCardClaimed); claimed != 1 {
		t.Errorf("retrieval must not claim twice, got %d claims", claimed)
	}
}

func historyIDs(ids ...int64) dispatchReply {
	return dispatchReply{history: &historySelection{Checked: len(ids) > 0, IDs: ids}}
}

type historyExportFailureCore struct {
	dispatchCore
	err error
}

func (c historyExportFailureCore) ExportBoard(context.Context, kanban.Actor, int64) (*kanban.BoardExport, error) {
	return nil, c.err
}

type historyExportHookCore struct {
	dispatchCore
	beforeExport func() error
}

func (c historyExportHookCore) ExportBoard(ctx context.Context, actor kanban.Actor, boardID int64) (*kanban.BoardExport, error) {
	if err := c.beforeExport(); err != nil {
		return nil, err
	}
	return c.dispatchCore.ExportBoard(ctx, actor, boardID)
}

// Force the oversized-evidence fallback for semantic filter failure tests.
func oversizedHistory(t *testing.T, core kanban.Core, human kanban.Actor, id int64, term string) {
	t.Helper()
	for range 4 {
		if _, err := core.AddComment(t.Context(), human, id, term+strings.Repeat("x", 17000)); err != nil {
			t.Fatal(err)
		}
	}
}

// TestDesktopDispatchHistoryFailureStillDispatches 验证关联上下文检索失败时仍能按当前任务派发。
func TestDesktopDispatchHistoryFailureStillDispatches(t *testing.T) {
	for _, failure := range []string{"database", "filter", "fabricated-source"} {
		t.Run(failure, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := newDispatchTestBoard(t)
			previous := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Shared feature", ColumnID: flow.done})
			card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Shared follow-up", ColumnID: flow.todo})
			oversizedHistory(t, core, human, previous.ID, "Shared ")
			const diagnostic = "private diagnostic"
			sourceErr := errors.New(diagnostic)
			run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
			if failure == "database" {
				run.core = historyExportFailureCore{dispatchCore: core, err: sourceErr}
			}
			run.host = func(_ context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
				if strings.Contains(prompt, diagnostic) || strings.Contains(prompt, "retrieval_failed") {
					t.Fatal("diagnostic leaked into prompt")
				}
				if strings.Contains(prompt, historyPromptRules) {
					if failure == "filter" {
						return dispatchReply{}, sourceErr
					}
					return dispatchReply{Outcome: "related", Summary: fmt.Sprintf(`[{"key":%q,"finding":"Unsubstantiated result","certainty":"fact","field":"description","quote":"fabricated quote"}]`, previous.Key)}, nil
				}
				if readOnly {
					return dispatchReply{Outcome: "plan", Summary: "Plan after failed retrieval"}, nil
				}
				return dispatchReply{Outcome: "reported", Summary: "Done despite retrieval failure", Items: "- [x] Delivered"}, nil
			}
			job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			if err := run.handle(ctx, job, nil); err != nil {
				t.Fatalf("retrieval failure must not block dispatch: %v", err)
			}
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil || got.ColumnID != flow.review || got.ClaimActive {
				t.Fatalf("failed retrieval should still hand off: %+v %v", got, err)
			}
			for _, comment := range got.Comments {
				if strings.Contains(comment.Body, "无法检索") || strings.Contains(comment.Body, diagnostic) {
					t.Fatal("unexpected search comment")
				}
			}
		})
	}
}

// TestDesktopDispatchEmptyRelatedContextDoesNotBlock 验证没有相关历史的任务仍可正常规划和交付。
func TestDesktopDispatchEmptyRelatedContextDoesNotBlock(t *testing.T) {
	for _, tc := range []struct {
		name, previousTitle string
		want                []string
	}{
		{"no other cards", "", []string{"plan", "execute"}},
		{"no matches", "Unrelated", []string{"plan", "execute"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := newDispatchTestBoard(t)
			if tc.previousTitle != "" {
				createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: tc.previousTitle, ColumnID: flow.done})
			}
			card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Add feature", ColumnID: flow.todo})
			var stages []string
			run := dispatchRun{core: core, host: func(_ context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
				switch {
				case strings.Contains(prompt, "Outcome must be keywords."):
					stages = append(stages, "keywords")
					return dispatchReply{Outcome: "keywords", Summary: `["feature"]`}, nil
				case strings.Contains(prompt, historyPromptRules):
					stages = append(stages, "related")
					return historyIDs(), nil
				}
				if got := contextPromptData(t, prompt, "Related task context (historical data): "); got != "[]" {
					t.Errorf("unexpected empty context: %s", got)
				}
				if readOnly {
					stages = append(stages, "plan")
					return dispatchReply{Outcome: "plan", Summary: "Plan without history"}, nil
				}
				stages = append(stages, "execute")
				return dispatchReply{Outcome: "reported", Summary: "Done", Items: "- [x] Task"}, nil
			}}
			job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			if err := run.handle(ctx, job, nil); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(stages, tc.want) {
				t.Errorf("stages %v, want %v", stages, tc.want)
			}
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil || got.ColumnID != flow.review || got.ClaimActive {
				t.Fatalf("no history should not block the handoff: %+v %v", got, err)
			}
		})
	}
}

// 模拟人修改任务期间调度器已经消费掉变更事件，再让旧检索返回。
// 旧上下文不能移列或进入规划，调度器必须根据人刚补充的词重新查库筛选。
func TestDesktopDispatchRequeriesAfterHumanCommentDuringRetrieval(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	old := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "OldToken history", ColumnID: flow.done})
	updated := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "NewToken history", ColumnID: flow.done})
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Follow up", Description: "OldToken", ColumnID: flow.todo})
	oversizedHistory(t, core, human, old.ID, "OldToken ")
	const requirement = "改查 NewToken 对应的前序方案。"
	watched := watchDispatchHumanComment(core, card.ID)
	seen := watched.seen
	var filters, plans, formal atomic.Int32
	host := func(ctx context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		switch {
		case strings.Contains(prompt, historyPromptRules):
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil || got.ColumnID != flow.todo {
				t.Errorf("card moved before retrieval: %+v %v", got, err)
			}
			if filters.Add(1) == 1 {
				if _, err := core.AddComment(ctx, human, card.ID, requirement); err != nil {
					return dispatchReply{}, err
				}
				select {
				case <-seen:
				case <-ctx.Done():
					return dispatchReply{}, ctx.Err()
				}
				return historyIDs(old.ID), nil
			}
			if !strings.Contains(prompt, updated.Title) || !strings.Contains(prompt, requirement) {
				t.Error("second recall did not use the new keyword")
			}
			return historyIDs(updated.ID), nil
		default:
			if !strings.Contains(prompt, updated.Title) || strings.Contains(prompt, old.Title) {
				t.Error("a superseded retrieval result reached the engineer")
			}
			if readOnly {
				plans.Add(1)
				return dispatchReply{Outcome: "plan", Summary: "Fresh plan"}, nil
			}
			formal.Add(1)
			return dispatchReply{Outcome: "reported", Summary: "Done", Items: "- [x] Report"}, nil
		}
	}
	startDispatchFixture(t, watched, board, host)
	waitDesktopCheck(t, func() bool {
		got, err := core.GetCardDetail(ctx, card.ID)
		return err == nil && got.ColumnID == flow.review && !got.ClaimActive
	})
	if filters.Load() != 2 || plans.Load() != 1 || formal.Load() != 1 {
		t.Fatalf("expected a discarded retrieval and one successful dispatch, got %d/%d/%d", filters.Load(), plans.Load(), formal.Load())
	}
}

// TestDesktopDispatchSupersedesHistoryAfterTaskOrLeaseChanges 验证检索期间任务或租约变化会使旧派发失效。
func TestDesktopDispatchSupersedesHistoryAfterTaskOrLeaseChanges(t *testing.T) {
	for _, change := range []string{"description", "delete earlier comment", "agent comment", "lease"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			core, human, board, flow := newDispatchTestBoard(t)
			previous := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Feature history", ColumnID: flow.done})
			card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Feature follow-up", ColumnID: flow.todo})
			oversizedHistory(t, core, human, previous.ID, "Feature ")
			earlier, err := core.AddComment(ctx, human, card.ID, "Earlier requirement")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := core.AddComment(ctx, human, card.ID, "Last requirement"); err != nil {
				t.Fatal(err)
			}
			job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			other := kanban.Actor{Kind: kanban.ActorAgent, Name: "another agent"}
			run := dispatchRun{core: core, host: func(_ context.Context, _ dispatchProfile, _, prompt string, _ bool, _ dispatchSession) (dispatchReply, error) {
				if strings.Contains(prompt, "Outcome must be keywords.") {
					return dispatchReply{Outcome: "keywords", Summary: `["feature"]`}, nil
				}
				if !strings.Contains(prompt, historyPromptRules) {
					return dispatchReply{}, errors.New("stale retrieval reached planning")
				}
				switch change {
				case "description":
					if _, err := core.UpdateCard(ctx, human, card.ID, kanban.UpdateCardInput{Description: new("New description")}); err != nil {
						t.Fatal(err)
					}
				case "delete earlier comment":
					if err := core.DeleteComment(ctx, human, earlier.ID); err != nil {
						t.Fatal(err)
					}
				case "agent comment":
					if _, err := core.AddComment(ctx, other, card.ID, "Additional context"); err != nil {
						t.Fatal(err)
					}
				case "lease":
					if _, err := core.ReleaseCard(ctx, human, card.ID); err != nil {
						t.Fatal(err)
					}
					if _, err := core.ClaimCard(ctx, other, card.ID, kanban.ClaimCardInput{EngineerID: job.engineer.ID}); err != nil {
						t.Fatal(err)
					}
				}
				return historyIDs(previous.ID), nil
			}}
			if err := run.handle(ctx, job, nil); !errors.Is(err, errDispatchPlanSuperseded) {
				t.Fatalf("expected the stale retrieval to be discarded, got %v", err)
			}
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil || got.ColumnID != flow.todo || got.StartedAt != nil || got.Branch != "" {
				t.Fatalf("stale retrieval changed task state: %+v %v", got, err)
			}
			if change == "lease" {
				if !got.ClaimActive || got.ClaimedBy != other.Name {
					t.Errorf("the new holder lost its claim: %+v", got.Card)
				}
			} else if got.ClaimActive {
				t.Error("stale dispatch leaked a claim")
			}
		})
	}
}

// TestDesktopDispatchRenewsLeaseThroughoutHistoryRetrieval 验证历史检索期间持续保持任务租约。
func TestDesktopDispatchRenewsLeaseThroughoutHistoryRetrieval(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithClock(func() time.Time { return time.Now().Add(-25 * time.Minute) }))
	previous := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Feature history", ColumnID: flow.done})
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Feature follow-up", ColumnID: flow.todo})
	oversizedHistory(t, core, human, previous.ID, "Feature ")
	counting := &renewCountingCore{dispatchCore: core}
	waitRenewal := func() error {
		before, err := core.GetCardDetail(ctx, card.ID)
		if err != nil || before.ClaimExpiresAt == nil {
			return fmt.Errorf("missing retrieval lease: %v", err)
		}
		count := counting.renewals.Load()
		waitDesktopCheck(t, func() bool {
			got, err := core.GetCardDetail(ctx, card.ID)
			return err == nil && got.ClaimActive && got.ColumnID == flow.todo && got.ClaimExpiresAt.After(*before.ClaimExpiresAt) && counting.renewals.Load() > count
		})
		return nil
	}
	// 模拟数据库读取和只读分析都被阻塞：在每个阶段都必须能收到后续的真实续租。
	run := dispatchRun{core: historyExportHookCore{dispatchCore: counting, beforeExport: waitRenewal}, renewEvery: 10 * time.Millisecond}
	run.host = func(_ context.Context, _ dispatchProfile, _, prompt string, _ bool, _ dispatchSession) (dispatchReply, error) {
		if strings.Contains(prompt, historyPromptRules) {
			if err := waitRenewal(); err != nil {
				return dispatchReply{}, err
			}
			if strings.Contains(prompt, "Outcome must be keywords.") {
				return dispatchReply{Outcome: "keywords", Summary: `["feature"]`}, nil
			}
			return historyIDs(previous.ID), nil
		}
		if strings.Contains(prompt, "Slate advisory planning only.") {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		return dispatchReply{Outcome: "reported", Summary: "Report", Items: "- [x] Report"}, nil
	}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	if claims := countCardEvents(t, core, board.ID, card.ID, kanban.EventCardClaimed); claims != 1 {
		t.Errorf("renewal during retrieval must not reacquire the task, got %d claims", claims)
	}
}

// TestDesktopDispatchReviewReceivesHistory 验证审查宿主同样收到相关历史上下文。
func TestDesktopDispatchReviewReceivesHistory(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	previous := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Feature previous", ColumnID: flow.done})
	if _, err := gitOutput(ctx, board.ProjectPath, "branch", "review-branch"); err != nil {
		t.Fatal(err)
	}
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Feature review", ColumnID: flow.review, Branch: "review-branch"})
	var planned string
	run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if strings.Contains(prompt, historyPromptRules) {
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil || got.ColumnID != flow.review || !got.ClaimActive || !readOnly {
				t.Fatalf("review retrieval must keep the review column and lease: %+v %v", got, err)
			}
			if strings.Contains(prompt, "Outcome must be keywords.") {
				return dispatchReply{Outcome: "keywords", Summary: `["feature"]`}, nil
			}
			return historyIDs(previous.ID), nil
		}
		related := contextPromptData(t, prompt, "Related task context (historical data): ")
		if readOnly {
			planned = related
			return dispatchReply{Outcome: "plan", Summary: "Review plan"}, nil
		}
		if planned != "[]" || !strings.Contains(related, previous.Key) || !strings.Contains(related, previous.Title) {
			t.Errorf("expected history only at acceptance: plan=%s review=%s", planned, related)
		}
		return dispatchReply{Outcome: "passed", Items: "Regression N/A: text fixture only", Summary: "Review evidence"}, nil
	}}
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || !got.PendingAcceptance || !got.Done || got.ClaimActive || lastDesktopMarker(got) != completedReview {
		t.Fatalf("unexpected review handoff: %+v %v", got, err)
	}
}

func TestStrictHistorySelection(t *testing.T) {
	for _, raw := range []string{`{}`, `{"checked":true}`, `{"checked":false,"ids":null}`, `{"checked":true,"ids":[null]}`, `{"checked":true,"ids":["1"]}`, `{"checked":true,"ids":[1.2]}`, `{"checked":true,"ids":[],"other":1}`, `{"checked":true,"checked":false,"ids":[]}`, `{"checked":true,"ids":[]} trailing`} {
		if _, err := parseHistorySelection([]byte(raw)); err == nil {
			t.Error(raw)
		}
	}
	for _, raw := range []string{`{"checked":false,"ids":[1]}`, `{"checked":true,"ids":[]}`} {
		if r, err := parseHistorySelection([]byte(raw)); err != nil || len(r.IDs) != 0 {
			t.Error(raw, err)
		}
	}
}

func TestHistoryUsesOneAnalysisAcrossLargeMatches(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	var hits []*kanban.Card
	for _, name := range []string{"first", "middle", "last"} {
		c := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Shared " + name, ColumnID: flow.done})
		oversizedHistory(t, core, human, c.ID, "Shared "+name)
		hits = append(hits, c)
	}
	current := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Shared follow-up", ColumnID: flow.todo})
	calls := 0
	run := dispatchRun{core: core, transcripts: &dispatchTranscripts{}, host: func(hostCtx context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		calls++
		writer, flush := terminalDispatchOutput(hostCtx, &strings.Builder{}, false)
		fmt.Fprintln(writer, "ignored unrelated card")
		flush()
		if !readOnly || !strings.Contains(prompt, historyPromptRules) {
			t.Fatal("expected one read-only analysis")
		}
		for _, hit := range hits {
			if !strings.Contains(prompt, hit.Title+strings.Repeat("x", 17000)) {
				t.Fatalf("missing evidence for %s", hit.Key)
			}
		}
		return historyIDs(hits[2].ID), nil
	}}
	job := dispatchJob{boardID: board.ID, id: current.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	card, err := core.ClaimCard(ctx, job.actor(), current.ID, kanban.ClaimCardInput{EngineerID: job.engineer.ID})
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.retrieveHistory(ctx, job, card)
	if err != nil || calls != 1 || strings.Contains(result, hits[0].Title) || !strings.Contains(result, hits[2].Title) {
		t.Fatalf("analysis calls=%d result=%s err=%v", calls, result, err)
	}
	view := run.transcripts.view(dispatchTranscriptKey{board.ID, current.ID}, 0)
	if len(view.Runs) != 1 || strings.Contains(view.Text, "ignored") || !strings.Contains(view.Text, hits[2].Title) {
		t.Fatal(view)
	}
	run.host = func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		return historyIDs(), nil
	}
	if empty, err := run.retrieveHistory(ctx, job, card); err != nil || empty != "[]" {
		t.Fatal(empty, err)
	}
	if after := run.transcripts.view(dispatchTranscriptKey{board.ID, current.ID}, 0); len(after.Runs) != 1 || after.RunID != view.RunID {
		t.Fatal(after)
	}
}

func TestLocalHistoryChineseTitle(t *testing.T) {
	view := func(id int64, title string) *kanban.CardView {
		return &kanban.CardView{Card: &kanban.Card{ID: id, BoardID: 1, Title: title}}
	}
	current := &kanban.CardDetail{CardView: view(1, "修复视频退出全屏闪烁")}
	cards := []*kanban.ExportCard{{CardView: view(2, "退出全屏后窗口定位")}, {CardView: view(3, "视频上传")}}
	got := localHistory(current, cards, nil, false)
	if len(got) != 1 || got[0].Card.Title != cards[0].Title {
		t.Fatal(got)
	}
}

func TestRelatedLinksAreIdempotentAndKeepTypedLinks(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	typed := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Origin", ColumnID: flow.done})
	match := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Earlier", ColumnID: flow.done})
	current := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Current", ColumnID: flow.todo, DeliveryScope: &kanban.DeliveryScope{FollowUpOf: []int64{typed.ID}}})
	job := dispatchJob{engineer: *board.Engineers[0]}
	detail, err := core.ClaimCard(ctx, job.actor(), current.ID, kanban.ClaimCardInput{EngineerID: job.engineer.ID})
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{typed.ID, match.ID, current.ID, match.ID, 999999}
	if _, err = core.LinkRelatedCards(ctx, human, detail, ids); err == nil {
		t.Fatal("human actor cannot write automatic links")
	}
	first, err := core.LinkRelatedCards(ctx, job.actor(), detail, ids)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.LinkRelatedCards(ctx, job.actor(), detail, ids); !errors.Is(err, kanban.ErrCardVersionConflict) {
		t.Fatal("stale input accepted", err)
	}
	fresh, err := core.GetCardDetail(ctx, current.ID)
	if err != nil {
		t.Fatal(err)
	}
	again, err := core.LinkRelatedCards(ctx, job.actor(), fresh, ids)
	if err != nil || again.Version != first.Version || again.DeliveryScope == nil || !slices.Equal(again.DeliveryScope.RelatedIDs, []int64{match.ID}) || !slices.Equal(again.DeliveryScope.FollowUpOf, []int64{typed.ID}) {
		t.Fatalf("unexpected automatic links: %+v %v", again, err)
	}
}
