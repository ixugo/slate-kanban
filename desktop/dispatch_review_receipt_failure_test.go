package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/stores/blobfs"
)

type failedImageResource struct{ kanban.ResourceStorer }

func (r failedImageResource) Save(string, []byte) error {
	return errors.New("synthetic final resource write failure")
}

type feedbackReviewMoveCore struct {
	dispatchCore
	human kanban.Actor
	sent  bool
}

func (c *feedbackReviewMoveCore) MoveCard(ctx context.Context, actor kanban.Actor, id int64, in kanban.MoveCardInput) (*kanban.Card, error) {
	if in.FailedReview != nil && !c.sent {
		c.sent = true
		if _, err := c.dispatchCore.AddComment(ctx, c.human, id, "Fresh human feedback must supersede the review"); err != nil {
			return nil, err
		}
	}
	return c.dispatchCore.MoveCard(ctx, actor, id, in)
}

type failReviewMoveCore struct {
	dispatchCore
	err      error
	attempts int
}

func (c *failReviewMoveCore) MoveCard(ctx context.Context, actor kanban.Actor, id int64, in kanban.MoveCardInput) (*kanban.Card, error) {
	if in.FailedReview != nil {
		c.attempts++
		return nil, c.err
	}
	return c.dispatchCore.MoveCard(ctx, actor, id, in)
}

// The fake Claude executable actually runs, emits a valid NDJSON end_turn
// result, writes decodable PNGs into the supplied staging directory and exits
// zero. No provider call or external MCP request is made.
func TestDispatchReviewReceiptPublication(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	for _, scenario := range []string{"valid", "duplicate-corrected", "duplicate-exhausted", "transaction-rejected", "missing-screenshot", "storage-failed", "failed-cannot-pass", "feedback-race", "passed-storage-failed"} {
		t.Run(scenario, func(t *testing.T) {
			fixture := t.TempDir()
			t.Setenv("HOME", fixture)
			t.Setenv("PATH", fixture+":/usr/bin:/bin")
			write := func(name, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(fixture, name), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(fixture, "sample.png"), syntheticReviewPNG(t), 0600); err != nil {
				t.Fatal(err)
			}
			const script = `#!/usr/bin/python3
import json,os,re,shutil,sys
from pathlib import Path
home=Path(os.environ["SLATE_TEST_FIXTURE"]); prompt=sys.stdin.read()
staging=re.search(r'directly in ("[^"]+")',prompt)
if not staging and "FORMAT CORRECTION" not in prompt:
 print(json.dumps({"type":"result","subtype":"success","result":"{}","session_id":"` + continueThread + `"}));sys.exit(0)
counter=home/"calls"; attempt=int(counter.read_text())+1 if counter.exists() else 1; counter.write_text(str(attempt))
if staging:
 d=Path(json.loads(staging.group(1))); (home/"staging").write_text(str(d))
else:
 d=Path((home/"staging").read_text())
 assert "--resume" in sys.argv and "` + continueThread + `" in sys.argv, sys.argv
 assert "FORMAT CORRECTION" in prompt, prompt
for i in range(7 if os.environ["SLATE_TEST_CASE"]=="missing-screenshot" else 8): shutil.copy(home/"sample.png",d/("shot"+str(i)+".png"))
name="valid"
if os.environ["SLATE_TEST_CASE"]=="passed-storage-failed": name="passed-storage"
if os.environ["SLATE_TEST_CASE"]=="failed-cannot-pass": name="duplicate" if attempt==1 else "passed"
if os.environ["SLATE_TEST_CASE"]=="duplicate-exhausted" or (os.environ["SLATE_TEST_CASE"]=="duplicate-corrected" and attempt==1): name="duplicate"
print(json.dumps({"type":"result","subtype":"success","stop_reason":"end_turn","is_error":False,"session_id":"` + continueThread + `","result":(home/name).read_text()}))
`
			if err := os.WriteFile(filepath.Join(fixture, "claude"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SLATE_TEST_FIXTURE", fixture)
			t.Setenv("SLATE_TEST_CASE", scenario)
			receipt := func(duplicate bool) string {
				id := "R1-02"
				if duplicate {
					id = "R1-01"
				}
				body := fmt.Sprintf("<!-- slate-delivery:evidence -->\n- [ ] R1-01 阻塞（评论 ID 42）：Reproduced ZIP relation `/word/media/image.png`.\n- [ ] %s 阻塞(comment ID 43): Expected rendering was absent after fresh load.\nSlate return: defect\n<!-- slate-delivery:preview -->", id)
				for i := 0; i < 8; i++ {
					body += fmt.Sprintf("\n![Evidence](slate-upload:shot%d.png)", i)
				}
				body += "\n" + strings.Repeat("x", 4605-len(body)-1)
				if len(body) != 4605 {
					t.Fatal(len(body))
				}
				raw, _ := json.Marshal(map[string]string{"outcome": "failed", "summary": body, "items": ""})
				return string(raw)
			}
			write("valid", receipt(false))
			write("duplicate", receipt(true))
			write("passed", `{"outcome":"passed","summary":"Checks passed","items":"Regression N/A: text fixture"}`)
			write("passed-storage", `{"outcome":"passed","summary":"Independent checks passed.\n<!-- slate-delivery:preview -->\n运行截图\n![Evidence](slate-upload:shot0.png)","items":"Regression N/A: text fixture"}`)
			var resources kanban.ResourceStorer = blobfs.New(t.TempDir())
			if scenario == "storage-failed" || scenario == "passed-storage-failed" {
				resources = failedImageResource{ResourceStorer: resources}
			}
			core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(resources, blobfs.New(t.TempDir())))
			card, source := newMergeTestCard(t, core, human, board, flow)
			mergeTestCommit(t, source, "feature.txt", "implementation\n")
			for i := 1; i <= 2; i++ {
				if _, e := core.AddCommentWithExt(t.Context(), kanban.Actor{Kind: kanban.ActorAgent, Name: "old reviewer"}, card.ID, fmt.Sprintf("Prior failure %d", i), fmt.Sprintf(`{"failed_review_round":%d}`, i)); e != nil {
					t.Fatal(e)
				}
			}
			var store dispatchCore = core
			failing := &failReviewMoveCore{dispatchCore: core, err: kanban.ErrInvalidInput.WithMsg("simulated persistence rejection")}
			if scenario == "transaction-rejected" {
				store = failing
			}
			if scenario == "feedback-race" {
				store = &feedbackReviewMoveCore{dispatchCore: core, human: human}
			}
			run := dispatchRun{core: store, sessions: t.TempDir(), host: localDispatchHost}
			job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
			var block *dispatchBlock
			err := run.handle(t.Context(), job, &block)
			got, getErr := core.GetCardDetail(t.Context(), card.ID)
			if getErr != nil || got.ClaimActive {
				t.Fatalf("detail err=%v active=%v", getErr, got.ClaimActive)
			}
			calls, readErr := os.ReadFile(filepath.Join(fixture, "calls"))
			if readErr != nil {
				t.Fatal(readErr)
			}
			body := lastDesktopComment(got)
			switch scenario {
			case "valid", "duplicate-corrected", "missing-screenshot", "storage-failed":
				expected := "1"
				if scenario == "duplicate-corrected" {
					expected = "2"
				}
				images := 8
				if scenario == "missing-screenshot" {
					images = 7
					if !strings.Contains(body, "Staged screenshot is missing") {
						t.Fatalf("missing image diagnostic lost: %s", body)
					}
				}
				if scenario == "storage-failed" {
					images = 0
					if !strings.Contains(body, "board resource directory could not save") {
						t.Fatalf("storage diagnostic lost: %s", body)
					}
				}
				if err != nil || got.ColumnID != flow.dev || string(calls) != expected || strings.Count(body, "/api/v1/attachments/") != images || !strings.Contains(body, "R1-02") {
					t.Fatalf("review result not committed: err=%v col=%d calls=%s body=%q", err, got.ColumnID, calls, body)
				}
				expectedPNG := syntheticReviewPNG(t)
				for _, ref := range regexp.MustCompile(`/api/v1/attachments/([0-9a-f]{32})`).FindAllStringSubmatch(body, -1) {
					item, data, err := core.GetAttachment(t.Context(), ref[1])
					if err != nil || item.BoardID != board.ID || !bytes.Equal(data, expectedPNG) {
						t.Fatalf("invalid persisted screenshot: %v", err)
					}
				}
				active, archive := 0, 0
				for _, c := range got.Comments {
					if !strings.Contains(c.Ext, `"failed_review_round"`) {
						continue
					}
					if c.ReportArchivedBy == 0 {
						active++
					} else {
						archive++
					}
				}
				if active != 1 || archive != 2 {
					t.Fatalf("history folding not preserved after real receipt: active=%d archive=%d", active, archive)
				}

			case "feedback-race":
				if !errors.Is(err, errDispatchSuperseded) || got.ColumnID != flow.review || string(calls) != "1" || !strings.Contains(body, "task changed") || block != nil {
					t.Fatalf("old review crossed new feedback: err=%v col=%d calls=%s block=%+v body=%q", err, got.ColumnID, calls, block, body)
				}
			case "duplicate-exhausted", "transaction-rejected", "failed-cannot-pass", "passed-storage-failed":
				expected, reason := "4", "阻塞编号重复"
				if scenario == "failed-cannot-pass" {
					reason = "cannot become passed"
				}
				if scenario == "passed-storage-failed" {
					expected, reason = "1", "could not be saved to the board resource directory"
				}
				if scenario == "transaction-rejected" {
					expected, reason = "1", "simulated persistence rejection"
				}
				if err == nil || got.ColumnID != flow.review || string(calls) != expected || !strings.Contains(body, reason) {
					t.Fatalf("fault silently lost or retried: err=%v col=%d calls=%s block=%+v body=%q", err, got.ColumnID, calls, block, body)
				}
				if scenario == "duplicate-exhausted" || scenario == "failed-cannot-pass" {
					// The fourth deterministic receipt rejection now transitions
					// to the durable validation guard, not a local retry block.
					// The prior two real review reports remain separate.
					if got.ReviewLoop == nil {
						t.Fatal("validation guard was not persisted")
					}
					v := got.ReviewLoop.Validation
					round, _ := kanban.ReviewBatch(got.Comments)
					if block != nil || !got.ReviewLoop.GuardPending || v == nil || v.Attempts != kanban.ValidationGuardAttempts || v.Phase != "review" || v.EvidenceID == 0 || round != 3 {
						t.Fatalf("invalid program-validation guard, or inflated technical review count: block=%+v loop=%+v round=%d", block, got.ReviewLoop, round)
					}
				} else if block == nil || !block.retryAt.IsZero() || (got.ReviewLoop != nil && got.ReviewLoop.GuardPending) {
					t.Fatalf("non-format storage/persistence error incorrectly retried or guarded: block=%+v loop=%+v", block, got.ReviewLoop)
				}
				if scenario == "transaction-rejected" && (failing.attempts != 1 || !errors.Is(err, kanban.ErrInvalidInput)) {
					t.Fatalf("rejection attempts=%d err=%v", failing.attempts, err)
				}
			}
		})
	}
}
