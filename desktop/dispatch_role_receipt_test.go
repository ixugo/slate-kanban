package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestProjectedReceiptCanonicalEquivalence(t *testing.T) {
	k := "defect"
	for _, row := range []struct {
		outcome string
		review  bool
		fields  map[string]any
	}{
		{"ready", false, map[string]any{"task_items": []taskCheck{{Text: "Verified", Done: true}}, "delivery_scope": map[string]any{"kind": "full", "unverified": nil, "follow_up_of": nil, "regression_of": nil, "verifies": nil}, "replies": nil, "decision_replies": nil, "runtime_screenshot_deferral": nil}},
		{"reported", false, map[string]any{"task_items": []taskCheck{{Text: "Reported", Done: true}}, "delivery_scope": map[string]any{"kind": "full", "unverified": nil, "follow_up_of": nil, "regression_of": nil, "verifies": nil}, "replies": nil, "decision_replies": nil, "runtime_screenshot_deferral": nil}},
		{"blocked", false, nil}, {"continue", false, nil},
		{"passed", true, map[string]any{"regression": []regressionReceipt{{Kind: "not_applicable", Reason: "docs only"}}}},
		{"failed", true, map[string]any{"return_kind": k, "blockers": []kanban.ReworkItem{{ID: "R1-01", Text: "Observed actual failure"}}}},
		{"waiting", true, map[string]any{"review_wait": map[string]any{"external_blockers": []map[string]any{{"kind": "physical_environment", "criterion_ids": []string{}, "check": "Office client", "observed": "Application absent"}}, "completed_checks": []any{}, "remaining_local_checks": []any{}}}}, {"blocked", true, map[string]any{"review_wait": map[string]any{"external_blockers": []map[string]any{{"kind": "authorization", "criterion_ids": []string{}, "check": "External access", "observed": "Access not authorized"}}, "completed_checks": []any{}, "remaining_local_checks": []any{}}}}, {"continue", true, nil},
	} {
		t.Run(row.outcome+map[bool]string{true: "_review", false: "_dev"}[row.review], func(t *testing.T) {
			result := map[string]any{"outcome": row.outcome}
			v2 := map[string]any{"version": 2, "outcome": row.outcome, "task_items": nil, "blockers": nil, "replies": nil, "return_kind": nil, "delivery_scope": nil, "regression": nil, "decision_replies": nil, "runtime_screenshot_deferral": nil}
			current := map[string]any{"summary": "Observed actual result", "solution": "", "evidence": "Verified behavior", "risks": "", "preview": "", "screenshots": nil, "tests": nil, "result": result}
			for key, val := range current {
				if key != "result" {
					v2[key] = val
				}
			}
			for key, val := range row.fields {
				result[key] = val
				v2[key] = val
			}
			marshal := func(v any) []byte {
				raw, e := json.Marshal(v)
				if e != nil {
					t.Fatal(e)
				}
				return raw
			}
			old, e := parseStructuredReceipt(marshal(v2), row.review)
			if e != nil {
				t.Fatal(e)
			}
			got, e := parseStructuredReceipt(marshal(current), row.review)
			if e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(old, got) {
				t.Fatalf("different canonical receipt %#v %#v", old, got)
			}
			foreign := "regression"
			if row.outcome == "passed" {
				foreign = "blockers"
			}
			result[foreign] = nil
			if _, e := parseStructuredReceipt(marshal(current), row.review); e == nil {
				t.Fatal("outcome-inapplicable key accepted")
			}
			delete(result, foreign)
			for key, val := range row.fields {
				result[key] = val
			}
			current["version"] = 2
			if _, e := parseStructuredReceipt(marshal(current), row.review); e == nil {
				t.Fatal("mixed projection and legacy accepted")
			}
			delete(current, "version")
			delete(current, "summary")
			if _, e := parseStructuredReceipt(marshal(current), row.review); e == nil {
				t.Fatal("missing field accepted")
			}
		})
	}
}

func TestProjectedReceiptStrictFailureAndIDs(t *testing.T) {
	common := `"summary":"Actual result","solution":"","evidence":"Observed check","risks":"","preview":"","screenshots":null,"tests":null`
	input := func(result string) []byte { return []byte("{" + common + `,"result":` + result + "}") }
	for _, raw := range [][]byte{
		input(`{"outcome":"waiting","blockers":null}`),
		input(`{"outcome":"failed","return_kind":null,"blockers":[]}`),
		input(`{"outcome":"failed","return_kind":"defect","blockers":[{"id":"R1-01","text":"A defect"},{"id":"R1-01","text":"Another defect"}]}`),
		input(`{"outcome":"failed","outcome":"passed","regression":null}`),
	} {
		if _, err := parseStructuredReceipt(raw, true); err == nil {
			t.Fatalf("invalid receipt passed: %s", raw)
		}
	}
	failed, err := parseStructuredReceipt(input(`{"outcome":"failed","blockers":"invalid","return_kind":"defect"}`), true)
	if err == nil || failed.Outcome != "failed" {
		t.Fatalf("failed observation lost: %v %v", failed.Outcome, err)
	}
	overflow := strings.Replace(string(input(`{"outcome":"failed","return_kind":"defect","blockers":[{"id":"R1-01","text":"Observed failure"}]}`)), `"tests":null`, `"tests":[{"id":"test1","revision":"0123456789abcdef0123456789abcdef01234567","environment":"fixture","command":"test","scope":"fixture","start":9223372036854775808,"end":1,"state":"failed","exit":"1","intent":"normal","evidence":"log1"}]`, 1)
	if got, e := parseStructuredReceipt([]byte(overflow), true); e == nil || got.Outcome != "failed" {
		t.Fatalf("typed numeric failure lost failed verdict: %q %v", got.Outcome, e)
	}
	enormous := strings.Replace(overflow, "9223372036854775808", "1e400", 1)
	if got, e := parseStructuredReceipt([]byte(enormous), true); e == nil || got.Outcome != "failed" {
		t.Errorf("out-of-range JSON number lost failed observation: %q %v", got.Outcome, e)
	}
	conflicted := strings.Replace(enormous, `"outcome":"failed"`, `"outcome":"failed","outcome":"passed"`, 1)
	if got, e := parseStructuredReceipt([]byte(conflicted), true); e == nil || got.Outcome != "" {
		t.Errorf("ambiguous duplicate outcome interpreted: %q %v", got.Outcome, e)
	}

	raw := input(`{"outcome":"ready","task_items":[{"text":"Done","done":true}],"delivery_scope":{"kind":"full","unverified":null,"follow_up_of":[9007199254740993],"regression_of":null,"verifies":null},"replies":null,"decision_replies":[{"id":9007199254740993,"text":"Decision fulfilled"}],"runtime_screenshot_deferral":null}`)
	got, err := parseStructuredReceipt(raw, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.structured.Decisions[0].ID != 9007199254740993 || got.structured.DeliveryScope.FollowUpOf[0] != 9007199254740993 {
		t.Fatal("large ID rounded")
	}
	adjacent := bytes.Replace(raw, []byte(`"follow_up_of":[9007199254740993]`), []byte(`"follow_up_of":[9007199254740992,9007199254740993]`), 1)
	if got, e := parseStructuredReceipt(adjacent, false); e != nil || len(got.structured.DeliveryScope.FollowUpOf) != 2 {
		t.Errorf("distinct large IDs falsely rejected: %v", e)
	}
	repeated := bytes.Replace(adjacent, []byte("9007199254740992"), []byte("9007199254740993"), 1)
	if _, e := parseStructuredReceipt(repeated, false); e == nil {
		t.Error("duplicate large IDs accepted")
	}

	if bytes.Contains(structuredReceiptSchema(false), []byte(`"blockers"`)) || bytes.Contains(structuredReceiptSchema(true), []byte(`"task_items"`)) {
		t.Fatal("foreign role field advertised")
	}
	for _, review := range []bool{false, true} {
		if len(bytes.TrimSpace(structuredReceiptSchema(review))) >= len(bytes.TrimSpace(legacyStructuredReceiptSchema(review))) {
			t.Fatal("schema did not shrink")
		}
		t.Logf("review=%v schema bytes old=%d new=%d prompt=%d", review, len(legacyStructuredReceiptSchema(review)), len(structuredReceiptSchema(review)), len(structuredReceiptPrompt(review)))
	}
}

func TestProjectedReceiptOversizeFailedObservationAndStop(t *testing.T) {
	raw := func(n int) []byte {
		return []byte(`{"summary":"` + strings.Repeat("x", n) + `","result":{"outcome":"failed"}}`)
	}
	observed, err := parseStructuredReceipt(raw(70<<10), true)
	if !errors.Is(err, errReceiptSize) || developmentFormatError(err) == nil || observed.Outcome != "failed" {
		t.Fatalf("bounded oversize lost failed observation: %q %v", observed.Outcome, err)
	}
	tooBig, err := parseStructuredReceipt(raw(256<<10), true)
	if !errors.Is(err, errReceiptObservationLimit) || developmentFormatError(err) != nil || tooBig.Outcome != "" {
		t.Fatalf("unbounded receipt did not stop correction: %q %v", tooBig.Outcome, err)
	}
}

func TestNativeCheckpointCorrectionExactFields(t *testing.T) {
	raw := []byte(`{"summary":"actual development result","solution":"","evidence":"actual observed test","risks":"","preview":"","screenshots":null,"tests":[{"id":"dev-113","revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","environment":"mac arm64","command":"pnpm test --token SECRET_VALUE","scope":"preview","start":100,"end":101,"state":"passed","exit":"0","intent":"normal","evidence":"observed exit zero"}],"result":{"outcome":"reported","task_items":[{"text":"fix","done":true}],"replies":null,"delivery_scope":{"kind":"full","unverified":null,"follow_up_of":null,"regression_of":null,"verifies":null},"decision_replies":null,"runtime_screenshot_deferral":null}}`)
	_, err := parseStructuredReceipt(raw, false)
	if err == nil || developmentFormatError(err) == nil || !strings.Contains(err.Error(), "tests[0].environment") || strings.Contains(err.Error(), "SECRET_VALUE") {
		t.Fatalf("not actionable same-session correction: %v", err)
	}
}

func TestHistoricBareWaitingIsReadableButNotNewReceipt(t *testing.T) {
	raw := []byte(`{"version":2,"outcome":"waiting","summary":"Historic waiting note","solution":"","evidence":"","risks":"","preview":"","task_items":null,"blockers":null,"replies":null,"return_kind":null,"delivery_scope":null,"regression":null,"screenshots":null,"tests":null,"decision_replies":null,"runtime_screenshot_deferral":null}`)
	reply, err := parseStructuredReceipt(raw, true)
	if err != nil || reply.Outcome != "waiting" {
		t.Fatal("historic receipt cannot be read", err)
	}
	if err = validateStructuredAgainstCard(reply, &kanban.CardDetail{}, true); err == nil || !strings.Contains(err.Error(), "continue") {
		t.Fatalf("new bare waiting incorrectly accepted or not actionable: %v", err)
	}
}
