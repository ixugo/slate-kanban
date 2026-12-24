package mcpapi

import (
	json "encoding/json/v2"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

func TestCompactRoleMatrixPreservesOwnProofAndDetectsNewState(t *testing.T) {
	own := &kanban.AcceptanceEvidence{AcceptanceEvidenceInput: kanban.AcceptanceEvidenceInput{Outcome: "passed", RunID: "review-run", SourceCommentID: 8}}
	peer := &kanban.AcceptanceEvidence{AcceptanceEvidenceInput: kanban.AcceptanceEvidenceInput{Outcome: "passed", RunID: "dev-run", SourceCommentID: 7}, Actor: strings.Repeat("large peer proof", 100)}
	matrix := kanban.AcceptanceMatrix{Items: []kanban.AcceptanceMatrixItem{{AcceptanceCriterion: kanban.AcceptanceCriterion{ID: "criterion", Assertion: "actual expected result"}, Development: kanban.AcceptanceStatus{State: "unknown", Evidence: peer}, Review: kanban.AcceptanceStatus{State: "valid", Evidence: own}}}, History: []kanban.AcceptanceEvidence{*peer}}
	scope := &acceptanceScope{compactMatrix: true, reviewMatrix: true}
	// Caller normally omits history before projection.
	matrix.History = nil
	first, err := scope.projectMatrix(matrix, scopedMatrixIn{})
	if err != nil {
		t.Fatal(err)
	}
	result := first.(kanban.AcceptanceMatrix)
	if result.Items[0].Review.Evidence != own || result.Items[0].Development.Evidence != nil || !strings.Contains(result.Items[0].Development.Reason, "source comment 7") || matrix.Items[0].Development.Evidence != peer {
		t.Fatal(result, matrix)
	}
	before, _ := json.Marshal(matrix)
	after, _ := json.Marshal(result)
	if len(after) >= len(before) {
		t.Fatalf("not compact: %d -> %d", len(before), len(after))
	}
	t.Logf("role projection bytes %d -> %d", len(before), len(after))
	repeat, err := scope.projectMatrix(matrix, scopedMatrixIn{})
	if err != nil {
		t.Fatal(err)
	}
	if repeat.(map[string]any)["unchanged"] != true {
		t.Fatal(repeat)
	}
	if _, ok := mustProject(t, scope, matrix, scopedMatrixIn{Full: true}).(kanban.AcceptanceMatrix); !ok {
		t.Fatal("full request received a marker")
	}
	if _, ok := mustProject(t, scope, matrix, scopedMatrixIn{Target: &kanban.AcceptanceTarget{Binary: "artifact"}}).(kanban.AcceptanceMatrix); !ok {
		t.Fatal("targeted proof omitted")
	}
	matrix.Items[0].Review.State = "failed"
	if got := mustProject(t, scope, matrix, scopedMatrixIn{}).(kanban.AcceptanceMatrix); got.Items[0].Review.State != "failed" {
		t.Fatal(got)
	}
	got := mustProject(t, scope, matrix, scopedMatrixIn{History: true}).(kanban.AcceptanceMatrix)
	if got.Items[0].Development.Evidence != peer {
		t.Fatal("explicit history lost peer evidence")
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
