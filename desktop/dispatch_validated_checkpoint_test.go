package desktop

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestValidatedReceiptCheckpointRetainsExactFence(t *testing.T) {
	raw := []byte(`{"version":2,"outcome":"ready","summary":"Actual result","solution":"","evidence":"Actual test","risks":"","preview":"","task_items":[{"text":"Implemented","done":true}],"blockers":null,"replies":null,"return_kind":null,"delivery_scope":{"kind":"full","unverified":null,"follow_up_of":null,"regression_of":null,"verifies":null},"regression":null,"screenshots":null,"tests":null,"decision_replies":null,"runtime_screenshot_deferral":null}`)
	expected := validatedReceiptCheckpoint{State: "validated_pending_native_completion", CardID: 123, BoardID: 2, Version: 7, EngineerID: 3, ColumnID: 4, Actor: "reviewer", Feedback: "digest", Revision: "a", ReceiptHash: checkpointHash(raw)}
	dir, e := keepValidatedReceipt(t.Context(), dispatchSession{dir: t.TempDir()}, nil, raw, expected)
	if e != nil {
		t.Fatal(e)
	}
	p, e := os.ReadFile(filepath.Join(dir, "validated-stage.json"))
	if e != nil {
		t.Fatal(e)
	}
	var got validatedReceiptCheckpoint
	if e = json.Unmarshal(p, &got); e != nil || got != expected {
		t.Fatalf("stage=%+v error=%v", got, e)
	}
	saved, e := os.ReadFile(filepath.Join(dir, "receipt.json"))
	if e != nil || checkpointHash(saved) != expected.ReceiptHash {
		t.Fatal("receipt integrity", e)
	}
}

func TestValidatedReceiptAttemptDeduplicatesExactReceiptNotDifferentAttempts(t *testing.T) {
	a := []byte(`{"summary":"first actual","result":{"outcome":"ready","task_items":[{"text":"Actual done","done":true}],"delivery_scope":{"kind":"full"}}}`)
	b := []byte(`{"summary":"second actual","result":{"outcome":"ready","task_items":[{"text":"Actual done","done":true}],"delivery_scope":{"kind":"full"}}}`)
	session := dispatchSession{dir: t.TempDir()}
	x := newDispatchReceiptAttempt()
	cp := validatedReceiptCheckpoint{State: "validated_pending_native_completion", CardID: 123, BoardID: 2, ColumnID: 3, Version: 7, EngineerID: 9, Iteration: 1, Actor: "worker", Feedback: "current", Revision: "actual-head", ReceiptHash: checkpointHash(a)}
	if e := x.stage(t.Context(), session, nil, a, cp); e != nil {
		t.Fatal(e)
	}
	dir, e := x.preserve(session, nil, a, false)
	if e != nil || dir != x.dir {
		t.Fatal(dir, e)
	}
	if e = x.recordUnconfirmedTerminal(dir, a, errors.New("native did not exit normally")); e != nil {
		t.Fatal(e)
	}
	statusRaw, e := os.ReadFile(filepath.Join(dir, "unconfirmed-terminal.json"))
	if e != nil {
		t.Fatal(e)
	}
	var status map[string]string
	if e = json.Unmarshal(statusRaw, &status); e != nil || status["attempt_id"] != x.id || status["receipt_sha256"] != checkpointHash(a) || status["state"] != "native_completion_unconfirmed" || status["reason"] != "native did not exit normally" {
		t.Fatal(status, e)
	}
	diff, e := x.preserve(session, nil, b, false)
	if e != nil || diff == dir {
		t.Fatal("distinct receipt was merged", diff, e)
	}
	// Identical raw content in a different validated run/lease is still a
	// separate diagnostic record, never approved or merged by digest alone.
	y := newDispatchReceiptAttempt()
	cp.Version++
	if e = y.stage(t.Context(), session, nil, a, cp); e != nil {
		t.Fatal(e)
	}
	yDir, e := y.preserve(session, nil, a, false)
	if e != nil || yDir == dir || yDir == diff || y.id == x.id {
		t.Fatal("separate invocation merged", yDir, e)
	}
	// Even identical lease and payload must not cross actual native invocations.
	z := newDispatchReceiptAttempt()
	if e = z.stage(t.Context(), session, nil, a, cp); e != nil {
		t.Fatal(e)
	}
	zDir, e := z.preserve(session, nil, a, false)
	if e != nil || zDir == yDir || z.id == y.id {
		t.Fatal("same-lease separate invocation merged", zDir, e)
	}
	matches, e := filepath.Glob(filepath.Join(session.dir, "uncommitted-receipt-*", "receipt.json"))
	if e != nil || len(matches) != 4 {
		t.Fatal(matches, e)
	}
}
