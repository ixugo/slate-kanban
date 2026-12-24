package mcpapi

import (
	"context"
	"encoding/json"

	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCompactReviewBlockersAssignedBeforeAcknowledgement(t *testing.T) {
	raw := json.RawMessage(`{"summary":"independent review","result":{"outcome":"failed","return_kind":"defect","blockers":[{"id":"coverage","text":"wrong value remains visible during old load"},{"text":"retry value is not cached"}],"failure_keys":["stale-value","retry-cache"]}}`)
	tool, err := NewCompatibleResultTool(StructuredReceiptSchema(true), LegacyStructuredReceiptSchema(true), func(_ context.Context, r json.RawMessage) error {
		_, err := ParseStructuredReceipt(r, true)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	tool.BindReviewRound(2)
	out, err := tool.submit(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: raw}})
	if err != nil || out.IsError {
		t.Fatalf("first valid failed receipt rejected: %v %+v", err, out)
	}
	accepted, ok := tool.Accepted()
	if !ok {
		t.Fatal("missing accepted receipt")
	}
	reply, err := ParseStructuredReceipt(accepted, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := reply.Structured.Blockers; len(got) != 2 || got[0].ID != "R2-01" || got[1].ID != "R2-02" || got[1].Text != "retry value is not cached" {
		t.Fatalf("unexpected blockers: %+v", got)
	}
}

func TestCompactReviewBlockersCannotHideMalformedEvidence(t *testing.T) {
	for _, raw := range []string{
		`{"summary":"review","result":{"outcome":"failed","return_kind":"defect","blockers":[{"id":"x","text":""}]}}`,
		`{"summary":"review","result":{"outcome":"failed","return_kind":"defect","blockers":[{"id":42,"text":"real blocker"}]}}`,
		`{"summary":"review","result":{"outcome":"failed","return_kind":"defect","blockers":[{"text":"x","text":"y"}]}}`,
	} {
		normalized, err := NormalizeCompactReviewBlockers(json.RawMessage(raw), 1)
		if err == nil {
			_, err = ParseStructuredReceipt(normalized, true)
		}
		if err == nil {
			t.Fatalf("malformed evidence accepted: %s", raw)
		}
	}
}
