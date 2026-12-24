package mcpapi

import (
	"context"
	stdjson "encoding/json"
	json "encoding/json/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http/httptest"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

func TestCompactRoleMatrixPreservesOwnProofAndDetectsNewState(t *testing.T) {
	target := kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "isolated", WorktreeDirty: true, Binary: "go test", Parameters: "-race"}
	own := &kanban.AcceptanceEvidence{AcceptanceEvidenceInput: kanban.AcceptanceEvidenceInput{Outcome: "passed", RunID: "review-run", SourceCommentID: 8, Scope: kanban.AcceptanceRunScope{CriterionID: "criterion", Target: target}}}
	peer := &kanban.AcceptanceEvidence{AcceptanceEvidenceInput: kanban.AcceptanceEvidenceInput{Outcome: "passed", RunID: "dev-run", SourceCommentID: 7, Scope: kanban.AcceptanceRunScope{CriterionID: "criterion"}}, Actor: strings.Repeat("large peer proof", 100)}
	matrix := kanban.AcceptanceMatrix{Items: []kanban.AcceptanceMatrixItem{{AcceptanceCriterion: kanban.AcceptanceCriterion{ID: "criterion", Assertion: "actual expected result"}, Development: kanban.AcceptanceStatus{State: "unknown", Evidence: peer}, Review: kanban.AcceptanceStatus{State: "valid", Evidence: own}}}, History: []kanban.AcceptanceEvidence{*peer}}
	scope := &acceptanceScope{compactMatrix: true, reviewMatrix: true}
	result := mustProject(t, scope, matrix, scopedMatrixIn{}).(map[string]any)
	item := result["items"].([]map[string]any)[0]
	ownEvidence := item["review"].(map[string]any)["evidence"].(map[string]any)
	peerEvidence := item["development"].(map[string]any)["evidence"].(map[string]any)
	if ownEvidence["scope"].(map[string]any)["target"] != target || peerEvidence["scope"] != nil || peerEvidence["source_comment_id"] != int64(7) || matrix.Items[0].Development.Evidence != peer {
		t.Fatal(result, matrix)
	}
	before, _ := json.Marshal(matrix)
	after, _ := json.Marshal(result)
	if len(after) >= len(before) {
		t.Fatalf("not compact: %d -> %d", len(before), len(after))
	}
	t.Logf("role summary bytes %d -> %d", len(before), len(after))
	if got := mustProject(t, scope, matrix, scopedMatrixIn{}).(map[string]any); got["unchanged"] != true {
		t.Fatal(got)
	}
	if _, ok := mustProject(t, scope, matrix, scopedMatrixIn{Full: true}).(kanban.AcceptanceMatrix); !ok {
		t.Fatal("first explicit full omitted")
	}
	marker := mustProject(t, scope, matrix, scopedMatrixIn{Full: true}).(map[string]any)
	if marker["unchanged"] != true {
		t.Fatal(marker)
	}
	token := marker["recovery_token"].(string)
	recovered := mustProject(t, scope, matrix, scopedMatrixIn{Recover: token}).(kanban.AcceptanceMatrix)
	if recovered.Items[0].Review.Evidence != own {
		t.Fatal(recovered)
	}
	marker = mustProject(t, scope, matrix, scopedMatrixIn{Full: true, Recover: token}).(map[string]any)
	if marker["unchanged"] != true || marker["recovery_token"] != nil {
		t.Fatal("repeated full escaped bound", marker)
	}
	if got := mustProject(t, scope, matrix, scopedMatrixIn{CriterionID: "criterion", History: true}).(kanban.AcceptanceMatrix); got.Items[0].Development.Evidence != peer || len(got.History) != 1 {
		t.Fatal(got)
	}
	if _, err := scope.projectMatrix(matrix, scopedMatrixIn{CriterionID: "invalid"}); err == nil {
		t.Fatal("foreign criterion accepted")
	}
	if _, ok := mustProject(t, scope, matrix, scopedMatrixIn{Target: &target}).(kanban.AcceptanceMatrix); !ok {
		t.Fatal("targeted proof omitted")
	}
	matrix.Items[0].Review.State = "failed"
	got := mustProject(t, scope, matrix, scopedMatrixIn{}).(map[string]any)
	if got["items"].([]map[string]any)[0]["review"].(map[string]any)["state"] != "failed" {
		t.Fatal(got)
	}
	if got := mustProject(t, scope, matrix, scopedMatrixIn{History: true}).(kanban.AcceptanceMatrix); got.Items[0].Development.Evidence != peer {
		t.Fatal(got)
	}
}

type matrixFixture struct {
	AcceptanceCore
	m kanban.AcceptanceMatrix
}

func (f matrixFixture) GetAcceptanceMatrix(_ context.Context, _ int64, _ *kanban.AcceptanceTarget) (kanban.AcceptanceMatrix, error) {
	return f.m, nil
}

func TestCompactRoleMatrixScopedMCPTextOnly(t *testing.T) {
	tool, err := NewResultTool(stdjson.RawMessage(`{"type":"object"}`), func(context.Context, stdjson.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	m := kanban.AcceptanceMatrix{Items: []kanban.AcceptanceMatrixItem{{AcceptanceCriterion: kanban.AcceptanceCriterion{ID: "criterion", Assertion: "true assertion"}, Development: kanban.AcceptanceStatus{State: "unknown"}, Review: kanban.AcceptanceStatus{State: "unknown"}}}}
	tool.ScopeAcceptance(matrixFixture{m: m}, 1, kanban.Actor{}, kanban.AcceptanceFence{}, func(context.Context) error { return nil })
	tool.CompactAcceptanceMatrix(false)
	srv := httptest.NewServer(tool.Handler())
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "model-tool-consumer", Version: "1"}, nil)
	sess, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	list, err := sess.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range list.Tools {
		if v.Name == "get_acceptance_matrix" && v.OutputSchema != nil {
			t.Fatalf("text-only response advertises required output schema: %+v", v.OutputSchema)
		}
	}
	out, err := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_acceptance_matrix", Arguments: map[string]any{}})
	if err != nil || out.IsError || out.StructuredContent != nil || len(out.Content) != 1 {
		t.Fatalf("want one text payload only: %v %+v", err, out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out.Content[0].(*mcp.TextContent).Text), &got); err != nil || got["items"] == nil {
		t.Fatal(err, got)
	}
}

func mustProject(t *testing.T, s *acceptanceScope, m kanban.AcceptanceMatrix, in scopedMatrixIn) any {
	t.Helper()
	o, e := s.projectMatrix(m, in)
	if e != nil {
		t.Fatal(e)
	}
	return o
}
