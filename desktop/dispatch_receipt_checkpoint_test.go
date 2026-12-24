package desktop

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestKeepUncommittedReceiptPreservesOnlyReferencedScreenshots(t *testing.T) {
	dir := t.TempDir()
	staging := t.TempDir()
	image := syntheticReviewPNG(t)
	if err := os.WriteFile(filepath.Join(staging, "proof.png"), image, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "unreferenced.png"), image, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(staging)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	raw := []byte(`{"version":2,"outcome":"ready","summary":"Actual result","solution":"","evidence":"Actual test","risks":"","preview":"","task_items":[{"text":"Implemented","done":true}],"blockers":null,"replies":null,"return_kind":null,"delivery_scope":{"kind":"full","unverified":null,"follow_up_of":null,"regression_of":null,"verifies":null},"regression":null,"screenshots":[{"filename":"proof.png","caption":"Actual photo"}],"tests":null,"decision_replies":null,"runtime_screenshot_deferral":null}`)
	saved, err := keepUncommittedReceipt(dispatchSession{dir: dir}, root, raw, false)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]byte{"receipt.json": raw, "screenshots/proof.png": image} {
		got, err := os.ReadFile(filepath.Join(saved, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("checkpoint %s mismatch: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(saved, "screenshots/unreferenced.png")); !os.IsNotExist(err) {
		t.Fatal("unreferenced image should not be stored")
	}
}
