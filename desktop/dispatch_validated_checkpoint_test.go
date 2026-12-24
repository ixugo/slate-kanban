package desktop

import (
	"encoding/json"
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
