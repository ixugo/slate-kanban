package mcpapi_test

import (
	"encoding/json"
	"strings"
	"testing"

	"slate-kanban/internal/web/mcpapi"
)

func sampleCheckpoint() M {
	return M{"id": "dev-113-1", "revision": strings.Repeat("a", 40), "environment": "macos-arm64", "command": "pnpm-test", "scope": "preview-regression", "start": 100, "end": 101, "state": "passed", "exit": "0", "intent": "normal", "evidence": "preview-test-output"}
}
func TestAdvertisedCheckpointConstraints(t *testing.T) {
	for _, schema := range []json.RawMessage{mcpapi.StructuredReceiptSchema(false), mcpapi.StructuredReceiptSchema(true), mcpapi.LegacyStructuredReceiptSchema(false), mcpapi.LegacyStructuredReceiptSchema(true)} {
		var raw struct {
			Properties map[string]struct {
				Items *struct{ Properties map[string]map[string]any }
			}
		}
		if err := json.Unmarshal(schema, &raw); err != nil {
			t.Fatal(err)
		}
		props := raw.Properties["tests"].Items.Properties
		for _, field := range []string{"id", "environment", "command", "scope", "evidence"} {
			if props[field]["pattern"] != "^[A-Za-z0-9][A-Za-z0-9_.-]{0,47}$" || props[field]["maxLength"] != float64(48) || props[field]["description"] == nil {
				t.Fatalf("%s not constrained: %v", field, props[field])
			}
		}
		if props["revision"]["pattern"] != "^[a-f0-9]{40}([a-f0-9]{24})?$" {
			t.Fatalf("revision not constrained: %v", props["revision"])
		}
	}
}

func TestMalformedCheckpointReportsExactFieldNoValue(t *testing.T) {
	for field, value := range map[string]any{"command": "pnpm test --token SECRET_VALUE", "environment": "macOS ARM64 SECRET_VALUE", "evidence": "all tests passed SECRET_VALUE", "scope": "invalid scope SECRET_VALUE", "id": "bad id SECRET_VALUE", "revision": "SECRET_VALUE", "state": "SECRET_VALUE", "exit": "SECRET_VALUE", "intent": "SECRET_VALUE", "start": int64(-1), "end": int64(99)} {
		t.Run(field, func(t *testing.T) {
			test := sampleCheckpoint()
			test[field] = value
			rec := guardianDevReceipt()
			rec["tests"] = []M{sampleCheckpoint(), test}
			raw, _ := json.Marshal(rec)
			_, err := mcpapi.ParseStructuredReceipt(raw, false)
			if err == nil || !strings.Contains(err.Error(), "tests[1]."+field) || strings.Contains(err.Error(), "SECRET_VALUE") {
				t.Fatalf("bad diagnostic: %v", err)
			}
		})
	}
}

func TestGuardianCheckpointCorrectionAllFields(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SLATE")
	c := s.card(t, b, b.doing, "Fixture")
	a := s.agent(t, "dev")
	snap := ok(t, a, "claim_card", M{"card_id": c.ID, "engineer_id": b.Engineers[0].ID, "delta": true}).Data
	checkpoint := sampleCheckpoint()
	checkpoint["environment"] = "mac arm64"
	checkpoint["command"] = "pnpm test --token SECRET_VALUE"
	checkpoint["evidence"] = "observed exit zero"
	receipt := guardianDevReceipt()
	receipt["tests"] = []M{checkpoint}
	args := M{"card_id": c.ID, "version": snap["version"], "engineer_id": b.Engineers[0].ID, "feedback_digest": snap["feedback_digest"], "receipt": receipt}
	got := call(t, a, "submit_development_receipt", args)
	for _, field := range []string{"environment", "command", "evidence"} {
		if !got.IsError || !strings.Contains(got.Text, "tests[0]."+field) {
			t.Fatalf("lost %s: %+v", field, got)
		}
	}
	if strings.Contains(got.Text, "SECRET_VALUE") {
		t.Fatalf("raw command leaked: %s", got.Text)
	}
	receipt["tests"] = []M{sampleCheckpoint()}
	ok(t, a, "submit_development_receipt", args)
}
