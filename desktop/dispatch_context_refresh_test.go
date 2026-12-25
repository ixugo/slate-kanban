package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestDispatchScopedContextReadsNewFeedbackWithoutRenewingReceiptFence(t *testing.T) {
	t.Run("old_receipt_rejected", func(t *testing.T) { exerciseScopedContextRefresh(t, true) })
	t.Run("clean_exit_without_receipt_rechecks", func(t *testing.T) { exerciseScopedContextRefresh(t, false) })
}
func exerciseScopedContextRefresh(t *testing.T, submitOld bool) {
	t.Helper()
	const addition = "New approval scope: rollback tests are excluded."
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Scoped content", ColumnID: flow.dev})
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	calls := 0
	var worktree, sessionDir, oldURL string
	var feedbackID, firstVersion int64
	d := dispatchRun{core: core, sessions: t.TempDir(), structuredReceipts: true, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		return dispatchReply{}, nil
	}}
	d.host = func(ctx context.Context, _ dispatchProfile, dir string, prompt string, readOnly bool, s dispatchSession) (dispatchReply, error) {
		if readOnly {
			t.Fatal("unexpected preparation model")
		}
		calls++
		if calls == 1 {
			worktree, sessionDir, oldURL = dir, s.dir, s.resultURL
			firstVersion = mustCard(t, core, card.ID).Version
			if e := os.WriteFile(filepath.Join(dir, "preserved-wip.txt"), []byte("already implemented"), 0600); e != nil {
				t.Fatal(e)
			}
			if err := s.rememberThread("11111111-2222-4333-8444-555555555555"); err != nil {
				t.Fatal(err)
			}
			added, err := core.AddComment(ctx, human, card.ID, addition)
			if err != nil {
				t.Fatal(err)
			}
			feedbackID = added.Comment.ID
		} else {
			current := mustCard(t, core, card.ID)
			id, err := s.priorThread()
			if calls != 2 || !s.mustResume || err != nil || id != "11111111-2222-4333-8444-555555555555" || sessionDir != s.dir || dir != worktree || oldURL == s.resultURL || current.Version != firstVersion || !current.ClaimActive || !strings.Contains(prompt, addition) {
				t.Fatal("feedback did not preserve authoritative same-native claim")
			}
			if b, e := os.ReadFile(filepath.Join(dir, "preserved-wip.txt")); e != nil || string(b) != "already implemented" {
				t.Fatalf("work lost: %q %v", b, e)
			}
		}
		call := func(name string, args map[string]any) map[string]any {
			t.Helper()
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.resultURL, strings.NewReader(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			var body map[string]any
			if err = json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			result, _ := body["result"].(map[string]any)
			if result == nil {
				t.Fatalf("missing result: %v", body)
			}
			return result
		}
		if calls == 2 {
			next := call("submit_result", map[string]any{"summary": "actual new report", "result": map[string]any{"outcome": "ready", "task_items": []any{map[string]any{"text": "checked feedback", "done": true}}, "delivery_scope": map[string]any{"kind": "full"}, "feedback_ack_ids": []int64{feedbackID}}})
			if _, accepted := s.resultTool.Accepted(); !accepted {
				t.Fatalf("new exact receipt refused: %v", next)
			}
			return dispatchReply{}, nil
		}

		result := call("get_task_context", map[string]any{"reason": "Instructions changed or context compacted"})
		encoded, _ := json.Marshal(result)
		if result["isError"] == true || !strings.Contains(string(encoded), addition) || !strings.Contains(string(encoded), "stale") {
			t.Fatalf("legal read of current feedback failed: %s", encoded)
		}
		if submitOld {
			old := call("submit_result", map[string]any{"summary": "old plan", "result": map[string]any{"outcome": "reported", "task_items": []any{map[string]any{"text": "old plan", "done": true}}, "delivery_scope": map[string]any{"kind": "full"}}})
			if _, accepted := s.resultTool.Accepted(); accepted || !errors.Is(s.resultTool.LastFailure(), errReviewFeedbackChanged) {
				t.Fatalf("old receipt illegally accepted: %v", old)
			}
		}
		return dispatchReply{}, errHostNativeResultMissing
	}
	var block *dispatchBlock
	err := d.handle(t.Context(), job, &block)
	got := mustCard(t, core, card.ID)
	if err != nil || calls != 2 || got.ClaimActive || got.PendingAcceptance || got.ColumnID != flow.review {
		t.Fatalf("new receipt should hand off on same lease: err=%v calls=%d card=%+v", err, calls, got.Card)
	}
	if b, e := os.ReadFile(filepath.Join(worktree, "preserved-wip.txt")); e != nil || string(b) != "already implemented" {
		t.Fatalf("work lost on safe exit: %q %v", b, e)
	}
	if !strings.Contains(mergeTestGit(t, worktree, "ls-tree", "-r", "--name-only", "HEAD"), "preserved-wip.txt") {
		t.Fatal("existing work not committed on handoff")
	}
}

func TestScopedContextKeepsVersionAndOwnershipFence(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "scope", ColumnID: flow.dev})
	job := dispatchJob{id: card.ID, boardID: board.ID, engineer: *board.Engineers[0], flow: flow}
	d := dispatchRun{core: core}
	claimed, err := core.ClaimCard(ctx, job.actor(), card.ID, kanban.ClaimCardInput{EngineerID: job.engineer.ID})
	if err != nil {
		t.Fatal(err)
	}
	hostCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	get := func() (string, error) {
		v, _, err := d.recoverScopedTaskContext(ctx, hostCtx, job, claimed, "original full scope")
		return v, err
	}
	if v, e := get(); e != nil || v != "original full scope" {
		t.Fatalf("stable context unavailable: %q %v", v, e)
	}
	changed := "new version private details"
	if _, e := core.UpdateCard(ctx, human, card.ID, kanban.UpdateCardInput{Description: &changed}); e != nil {
		t.Fatal(e)
	}
	v, e := get()
	if e != nil || !strings.Contains(v, "currently observed card version") || strings.Contains(v, changed) || strings.Contains(v, "original full scope") {
		t.Fatalf("old lease accessed new version or no useful notice: %q %v", v, e)
	}
	if _, e := core.ReleaseCard(ctx, job.actor(), card.ID); e != nil {
		t.Fatal(e)
	}
	if v, e := get(); e == nil || v != "" {
		t.Fatalf("released lease read %q %v", v, e)
	}
	if _, e := core.ClaimCard(ctx, job.actor(), card.ID, kanban.ClaimCardInput{EngineerID: job.engineer.ID}); e != nil {
		t.Fatal(e)
	}
	if v, e := get(); e != nil || strings.Contains(v, changed) || !strings.Contains(v, "currently observed card version") {
		t.Fatalf("same-name new lease leaked %q %v", v, e)
	}
	cancel()
	if v, e := get(); e == nil || v != "" {
		t.Fatalf("stopped host accessed context %q %v", v, e)
	}
}
