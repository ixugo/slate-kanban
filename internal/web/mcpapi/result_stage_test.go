package mcpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestValidatedReceiptStageBeforeACK(t *testing.T) {
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "stage")
	calls := 0
	tool.StageValidatedReceipt(func(_ context.Context, raw json.RawMessage) error { calls++; return os.WriteFile(marker, raw, 0600) })
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	if out := callResult(t, server.URL, `{"outcome":"ready","summary":false}`); !out.Result.IsError {
		t.Fatal(out)
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("invalid schema staged")
	}
	raw := `{"outcome":"ready","summary":"actual evidence"}`
	out := callResult(t, server.URL, raw)
	if out.Result.IsError {
		t.Fatal(out)
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != raw {
		t.Fatalf("ACK before exact evidence durable stage: %q %v", got, err)
	}
	if out = callResult(t, server.URL, raw); !out.Result.IsError || calls != 1 {
		t.Fatal("duplicate stage", out, calls)
	}
}
func TestValidatedReceiptStageFailureIsOperational(t *testing.T) {
	tool, err := NewResultTool(json.RawMessage(testResultSchema), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	stageErr := errors.New("checkpoint storage unavailable")
	tool.StageValidatedReceipt(func(context.Context, json.RawMessage) error { return stageErr })
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	out := callResult(t, server.URL, `{"outcome":"ready","summary":"actual evidence"}`)
	if !out.Result.IsError || !tool.Exhausted() || !errors.Is(tool.LastFailure(), stageErr) {
		t.Fatal(out, tool.LastFailure())
	}
	if _, ok := tool.Accepted(); ok {
		t.Fatal("claimed acceptance without stage")
	}
}
