package mcpapi_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

type M = map[string]any

func guardianReceipt(outcome string, fields M) M {
	result := M{"outcome": outcome}
	for k, v := range fields {
		result[k] = v
	}
	return M{"summary": "Observed fixture outcome", "solution": "Verified scoped change", "evidence": "Independent command exit zero", "risks": "", "preview": "", "screenshots": nil, "tests": nil, "result": result}
}
func guardianDevReceipt() M {
	return guardianReceipt("reported", M{
		"task_items": []M{{"text": "Checked fixture", "done": true}},
		"replies":    nil, "decision_replies": nil, "runtime_screenshot_deferral": nil,
		"delivery_scope": M{"kind": "full", "unverified": nil, "follow_up_of": nil, "regression_of": nil, "verifies": nil},
	})
}
func TestGuardianStructuredHandoff(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "Fixture")
	a := s.agent(t, "dev")
	snapshot := ok(t, a, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[0].ID, "delta": true}).Data
	args := M{"card_id": c.ID, "version": snapshot["version"], "engineer_id": b.Engineers[0].ID, "feedback_digest": snapshot["feedback_digest"], "receipt": guardianDevReceipt()}
	outsider := s.agent(t, "other")
	fails(t, call(t, outsider, "submit_development_receipt", args), "ErrNotHolder")
	invalid := guardianDevReceipt()
	invalid["evidence"] = "Slate review: 123456..abcdef"
	args["receipt"] = invalid
	bad := call(t, a, "submit_development_receipt", args)
	if !bad.IsError || !strings.Contains(bad.Text, "receipt_format:") {
		t.Fatalf("expected actionable correction: %+v", bad)
	}
	args["receipt"] = guardianDevReceipt()
	ok(t, a, "submit_development_receipt", args)
	got := ok(t, a, "get_card", M{"card_id": c.ID}).Data
	if got["column_id"] != float64(b.review) {
		t.Fatalf("not handed off: %v", got)
	}
	r := s.agent(t, "review")
	review := ok(t, r, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[1].ID, "delta": true}).Data
	args = M{"card_id": c.ID, "version": review["version"], "engineer_id": b.Engineers[1].ID, "feedback_digest": review["feedback_digest"], "receipt": guardianReceipt("failed", M{"return_kind": "defect", "blockers": []M{{"id": "R1-01", "text": "Actual defect: expected A but found B; correct then retest"}}})}
	ok(t, r, "submit_review_receipt", args)
	got = ok(t, a, "get_card", M{"card_id": c.ID}).Data
	if got["column_id"] != float64(b.doing) {
		t.Fatalf("not returned: %v", got)
	}
}

func TestGuardianStructuredStaleFeedback(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "Fixture")
	a := s.agent(t, "dev")
	snapshot := ok(t, a, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[0].ID, "delta": true}).Data
	ok(t, s.human(t), "comment_card", M{"card_id": c.ID, "body": "New instruction"})
	args := M{"card_id": c.ID, "version": snapshot["version"], "engineer_id": b.Engineers[0].ID, "feedback_digest": snapshot["feedback_digest"], "receipt": guardianDevReceipt()}
	fails(t, call(t, a, "submit_development_receipt", args), "ErrCardVersionConflict")
}

func TestGuardianFailedReceiptCannotBecomePass(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.review, "Fixture")
	a := s.agent(t, "review")
	snapshot := ok(t, a, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[1].ID, "delta": true}).Data
	args := M{"card_id": c.ID, "version": snapshot["version"], "engineer_id": b.Engineers[1].ID, "feedback_digest": snapshot["feedback_digest"], "receipt": guardianReceipt("failed", M{})}
	bad := call(t, a, "submit_review_receipt", args)
	if !bad.IsError || !strings.Contains(bad.Text, "receipt_format:") {
		t.Fatalf("must require correction: %+v", bad)
	}
	args["receipt"] = guardianReceipt("passed", M{"regression": nil})
	for range 3 {
		got := call(t, a, "submit_review_receipt", args)
		if !got.IsError || !strings.Contains(got.Text, "cannot be changed to passed") {
			t.Fatalf("failure was lost: %+v", got)
		}
	}
	got := call(t, a, "submit_review_receipt", args)
	if !got.IsError {
		t.Fatalf("exhausted correction lease was allowed to write: %+v", got)
	}
	card := ok(t, a, "get_card", M{"card_id": c.ID}).Data
	if card["column_id"] != float64(b.review) {
		t.Fatalf("changed state: %v", card)
	}
	state, ok := card["review_loop"].(map[string]any)
	if !ok || state["guard_pending"] != true || state["validation_guard"] == nil || card["claim_active"] == true {
		t.Fatalf("fourth rejected validation was not guarded: %v", card)
	}
}

func TestGuardianStructuredApprovalDoesNotMerge(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.review, "Fixture")
	a := s.agent(t, "review")
	snap := ok(t, a, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[1].ID, "delta": true}).Data
	ok(t, a, "update_card", M{"card_id": c.ID, "branch": "slate/slate-1-fixture", "version": snap["version"]})
	snap = ok(t, a, "get_card", M{"card_id": c.ID, "delta": true}).Data
	args := M{"card_id": c.ID, "version": snap["version"], "engineer_id": b.Engineers[1].ID, "feedback_digest": snap["feedback_digest"], "receipt": guardianReceipt("passed", M{"regression": []M{{"kind": "not_applicable", "path": "", "reason": "documentation only"}}}), "base": strings.Repeat("a", 40), "head": strings.Repeat("b", 40)}
	out := ok(t, a, "submit_review_receipt", args).Data
	if out["merge_required"] != true || out["approval"] == nil {
		t.Fatalf("missing approval: %v", out)
	}
	card := ok(t, a, "get_card", M{"card_id": c.ID}).Data
	if card["column_id"] != float64(b.review) || card["done"] != false {
		t.Fatalf("bypassed merge: %v", card)
	}
}

func TestGuardianStructuredIndependentScreenshot(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := ok(t, s.human(t), "create_card", M{"board_id": b.ID, "column_id": b.doing, "title": "UI fixture", "evidence_type": "ui"}).Data
	id := c["id"]
	a := s.agent(t, "dev")
	snap := ok(t, a, "claim_card", M{"card_id": id, "engineer_id": b.Engineers[0].ID, "delta": true}).Data
	token := ok(t, a, "upload_image", M{"board_id": b.ID, "path": writeImage(t, "dev.png", receiptPNG(t, 1))}).Data["token"]
	devReceipt := guardianDevReceipt()
	devReceipt["screenshots"] = []M{{"filename": token, "caption": "development screenshot"}}
	ok(t, a, "submit_development_receipt", M{"card_id": id, "version": snap["version"], "engineer_id": b.Engineers[0].ID, "feedback_digest": snap["feedback_digest"], "receipt": devReceipt})
	r := s.agent(t, "review")
	snap = ok(t, r, "claim_card", M{"card_id": id, "engineer_id": b.Engineers[1].ID, "delta": true}).Data
	ok(t, r, "update_card", M{"card_id": id, "branch": "slate/slate-1-ui", "version": snap["version"]})
	snap = ok(t, r, "get_card", M{"card_id": id, "delta": true}).Data
	rec := guardianReceipt("passed", M{"regression": []M{{"kind": "not_applicable", "path": "", "reason": "fixture"}}})
	rec["screenshots"] = []M{{"filename": token, "caption": "stale development screenshot"}}
	args := M{"card_id": id, "version": snap["version"], "engineer_id": b.Engineers[1].ID, "feedback_digest": snap["feedback_digest"], "receipt": rec, "base": strings.Repeat("a", 40), "head": strings.Repeat("b", 40)}
	fails(t, call(t, r, "submit_review_receipt", args), "ErrInvalidInput")
	fresh := ok(t, r, "upload_image", M{"board_id": b.ID, "path": writeImage(t, "review.png", receiptPNG(t, 2))}).Data["token"]
	rec["screenshots"] = []M{{"filename": fresh, "caption": "independent screenshot"}}
	out := ok(t, r, "submit_review_receipt", args).Data
	if out["merge_required"] != true {
		t.Fatalf("expected approval only: %v", out)
	}
}

func receiptPNG(t *testing.T, red uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 320, 200))
	img.Set(0, 0, color.RGBA{R: red, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFencedApprovalProofMatchesDesktopContract(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.review, "Fixture")
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "reviewer"}
	card, err := s.core.ClaimCard(t.Context(), actor, c.ID, kanban.ClaimCardInput{EngineerID: b.Engineers[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	body := "Independent fixture evidence\nSlate review: " + base[:6] + ".." + head[:6]
	feedback := kanban.DispatchFeedbackDigest(card.Comments, actor.Name)
	// Remote/unverified callers cannot mint the desktop recovery marker.
	note, err := s.core.AddFencedReviewApproval(t.Context(), actor, card.ID, body, card.Version, actorEngineer(card), feedback, base, head, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(note.Ext, "review-approved") {
		t.Fatal("unverified approval marked trusted")
	}
	// The local verification adapter is the only caller allowed to request it.
	note, err = s.core.AddFencedReviewApproval(t.Context(), actor, card.ID, body, card.Version, actorEngineer(card), feedback, base, head, true)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := s.core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ext map[string]string
	if err := json.Unmarshal([]byte(note.Ext), &ext); err != nil {
		t.Fatal(err)
	}
	if ext["desktop_marker"] != "<!-- slate-desktop:review-approved -->" || ext["proof"] != kanban.ReviewApprovalProof(latest, base, head) || ext["dispatch_feedback"] != kanban.ReviewApprovalFeedback(latest, actor.Name) {
		t.Fatalf("approval proof doesn't bind current state: %v", ext)
	}
}
func actorEngineer(card *kanban.CardDetail) int64 { return card.ClaimEngineerID }

func TestGuardianScopeReceiptRejectsCommentAndForeignIDsBeforeHandoff(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SCOPE")
	other := s.seed(t, "FOREIGN")
	c := s.card(t, b, b.doing, "Fixture")
	linked := s.card(t, b, b.doing, "Real task")
	foreign := s.card(t, other, other.doing, "Foreign")
	a := s.agent(t, "dev")
	var commentID any
	for range 8 {
		commentID = ok(t, a, "comment_card", M{"card_id": c.ID, "body": "Synthetic evidence"}).Data["id"]
	}
	snap := ok(t, a, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[0].ID, "delta": true}).Data
	receipt := guardianDevReceipt()
	scope := receipt["result"].(M)["delivery_scope"].(M)
	args := M{"card_id": c.ID, "version": snap["version"], "engineer_id": b.Engineers[0].ID, "feedback_digest": snap["feedback_digest"], "receipt": receipt}
	for _, tc := range []struct {
		id   any
		hint string
	}{{commentID, "评论 ID"}, {foreign.ID, "不是本看板"}, {c.ID, "不能关联自身"}} {
		scope["verifies"] = []any{tc.id}
		got := call(t, a, "submit_development_receipt", args)
		if !got.IsError || !strings.Contains(got.Text, "receipt_format:") || !strings.Contains(got.Text, "delivery_scope.verifies[0]") || !strings.Contains(got.Text, tc.hint) {
			t.Fatalf("wrong diagnostic: %+v", got)
		}
	}
	scope["verifies"] = []int64{linked.ID}
	ok(t, a, "submit_development_receipt", args)
	d, err := s.core.GetCardDetail(t.Context(), c.ID)
	if err != nil || d.ColumnID != b.review || len(d.DeliveryScope.Verifies) != 1 || d.DeliveryScope.Verifies[0] != linked.ID {
		t.Fatal(d, err)
	}
}

func TestGuardianRootCauseReceiptRequiresCurrentCompletedServerUUID(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.review, "Fixture defect")
	a := s.agent(t, "review")
	snapshot := ok(t, a, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[1].ID, "delta": true}).Data
	started := ok(t, a, "start_test_run", M{"card_id": c.ID, "request_id": "fixture-before", "revision": strings.Repeat("a", 40), "environment": "linux", "command": "regression", "scope": "baseline"}).Data
	root := M{"return_kind": "defect", "blockers": []M{{"id": "R1-01", "text": "Actual fixture regression"}}, "root_cause_evidence": "Observed counterexample", "root_cause_test_id": "review110-fixture-before"}
	args := M{"card_id": c.ID, "version": snapshot["version"], "engineer_id": b.Engineers[1].ID, "feedback_digest": snapshot["feedback_digest"], "receipt": guardianReceipt("failed", root)}
	result := args["receipt"].(M)["result"].(M)
	for _, id := range []any{"review110-fixture-before", "00000000-0000-4000-8000-000000000001", started["id"]} {
		result["root_cause_test_id"] = id
		got := call(t, a, "submit_review_receipt", args)
		if !got.IsError || !strings.Contains(got.Text, "receipt_format:") || !strings.Contains(got.Text, "root_cause_test_id") {
			t.Fatalf("not actionable: %+v", got)
		}
		card, err := s.core.GetCardDetail(t.Context(), c.ID)
		if err != nil || card.ColumnID != b.review || card.ReviewLoop != nil {
			t.Fatalf("preflight mutated card: %v %v", card, err)
		}
	}
	finished := ok(t, a, "finish_test_run", M{"card_id": c.ID, "run_id": started["id"], "exit_code": 1}).Data
	if finished["state"] != "failed" {
		t.Fatal(finished)
	}
	result["root_cause_test_id"] = started["id"]
	ok(t, a, "submit_review_receipt", args)
	card, err := s.core.GetCardDetail(t.Context(), c.ID)
	if err != nil || card.ColumnID != b.doing || card.ReviewLoop == nil || len(card.ReviewLoop.Evidence) != 1 {
		t.Fatalf("valid durable proof rejected: %v %v", card, err)
	}
}

func TestGuardianAutoVisualWordsAndFigmaNoScreenshot(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := ok(t, s.human(t), "create_card", M{"board_id": b.ID, "column_id": b.doing, "title": "UI 页面按钮", "description": "Figma 需求", "url": "https://figma.com/design/x", "evidence_type": "auto", "branch": "slate/slate-1-fixture"}).Data
	id := c["id"]
	a := s.agent(t, "dev")
	snap := ok(t, a, "claim_card", M{"card_id": id, "engineer_id": b.Engineers[0].ID, "delta": true}).Data
	receipt := guardianDevReceipt()
	receipt["summary"] = "页面按钮实现"
	receipt["preview"] = "原型：https://figma.com/design/x，无运行截图"
	ok(t, a, "submit_development_receipt", M{"card_id": id, "version": snap["version"], "engineer_id": b.Engineers[0].ID, "feedback_digest": snap["feedback_digest"], "receipt": receipt})
	r := s.agent(t, "review")
	snap = ok(t, r, "claim_card", M{"card_id": id, "engineer_id": b.Engineers[1].ID, "delta": true}).Data
	review := guardianReceipt("passed", M{"regression": []M{{"kind": "not_applicable", "path": "", "reason": "fixture"}}})
	review["preview"] = "未提供运行截图"
	out := ok(t, r, "submit_review_receipt", M{"card_id": id, "version": snap["version"], "engineer_id": b.Engineers[1].ID, "feedback_digest": snap["feedback_digest"], "receipt": review, "base": strings.Repeat("a", 40), "head": strings.Repeat("b", 40)}).Data
	if out["merge_required"] != true {
		t.Fatal(out)
	}
}

func TestGuardianProgramValidationFourthRejection(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "Validation guard")
	a := s.agent(t, "development")
	held := ok(t, a, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[0].ID, "delta": true}).Data
	bad := guardianDevReceipt()
	bad["result"].(M)["task_items"] = []M{{"text": "Actual unfinished implementation", "done": false}}
	args := M{"card_id": c.ID, "version": held["version"], "engineer_id": b.Engineers[0].ID, "feedback_digest": held["feedback_digest"], "receipt": bad}
	for i := 1; i <= 4; i++ {
		res := call(t, a, "submit_development_receipt", args)
		if !res.IsError || !strings.Contains(res.Text, "task_items[0].done") {
			t.Fatalf("missing actual problem %d: %+v", i, res)
		}
		now := ok(t, a, "get_card", M{"card_id": c.ID}).Data
		if i < 4 {
			if now["claim_active"] != true {
				t.Fatal("early release before correction budget expired")
			}
		} else {
			if !strings.Contains(res.Text, "independent scheduling guard") {
				t.Fatal(res.Text)
			}
			state := now["review_loop"].(map[string]any)
			if now["claim_active"] == true || state["guard_pending"] != true || state["total"] != nil {
				t.Fatalf("not independently frozen: %+v", now)
			}
		}
	}
	guard := s.agent(t, "scheduler-guard")
	claim := ok(t, guard, "claim_review_guard", M{"card_id": c.ID, "engineer_id": b.Engineers[1].ID}).Data
	if claim["guard_lease_version"] == nil || claim["guard_targets"] == nil {
		t.Fatalf("guard missing typed fence/target: %+v", claim)
	}
	ok(t, guard, "resolve_review_guard", M{"card_id": c.ID, "version": claim["guard_lease_version"], "engineer_id": b.Engineers[1].ID, "feedback_digest": claim["feedback_digest"], "decision": M{"action": "inbox", "reason": "No viable additional investigation in this task"}})
	got := ok(t, a, "get_card", M{"card_id": c.ID}).Data
	if got["claim_active"] == true || got["column_id"] == float64(b.doing) {
		t.Fatalf("guard decision not applied: %+v", got)
	}
}
