package desktop

import (
	"bytes"
	"fmt"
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

func TestKeepRejectedReceiptBoundsAndValidatesEvidence(t *testing.T) {
	dir, staging := t.TempDir(), t.TempDir()
	root, err := os.OpenRoot(staging)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	image := syntheticReviewPNG(t)
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(staging, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("empty.png", nil)
	write("fake.png", []byte("\x89PNG\r\n\x1a\nnot-an-image"))
	write("oversize.png", make([]byte, 5<<20+1))
	write(".hidden.png", image)
	secret := filepath.Join(t.TempDir(), "private.png")
	if err := os.WriteFile(secret, image, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(staging, "link.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(staging, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("nested/private.png", image)
	oversizeRaw := append([]byte(`{"summary":"`), bytes.Repeat([]byte("a"), 256<<10)...)
	oversizeRaw = append(oversizeRaw, []byte(`"}`)...)
	if saved, err := keepRejectedReceipt(dispatchSession{dir: dir}, root, oversizeRaw); err != nil || saved != "" {
		t.Fatalf("retained empty or unsafe artifacts: %q %v", saved, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatal("empty checkpoint left behind")
	}
	write("proof.png", image)
	raw := []byte(`{"summary":"not accepted","screenshots":"malformed"}`)
	saved, err := keepRejectedReceipt(dispatchSession{dir: dir}, root, raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadDir(filepath.Join(saved, "screenshots"))
	if err != nil || len(got) != 1 || got[0].Name() != "proof.png" {
		t.Fatalf("unsafe or missing evidence: %v %v", got, err)
	}
	for name, want := range map[string][]byte{"rejected.json": raw, "screenshots/proof.png": image} {
		got, err := os.ReadFile(filepath.Join(saved, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("checkpoint %s mismatch: %v", name, err)
		}
		info, err := os.Stat(filepath.Join(saved, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("checkpoint is not private: %v %v", info, err)
		}
	}
}

func TestKeepRejectedReceiptLimitsImageCount(t *testing.T) {
	staging := t.TempDir()
	image := syntheticReviewPNG(t)
	for i := range 15 {
		if err := os.WriteFile(filepath.Join(staging, fmt.Sprintf("shot-%02d.png", i)), image, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(staging)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	saved, err := keepRejectedReceipt(dispatchSession{dir: t.TempDir()}, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(saved, "screenshots"))
	if err != nil || len(entries) != 12 {
		t.Fatalf("image limit not enforced: %d %v", len(entries), err)
	}
}
