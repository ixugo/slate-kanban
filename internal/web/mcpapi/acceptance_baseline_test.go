package mcpapi_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

func TestScopedBaselineClassificationActualMachineOutput(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "BASELINE")
	card := s.card(t, b, b.review, "historical diagnostic")
	other := s.card(t, b, b.review, "other card")
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	branch := "slate/baseline-work"
	if _, err := s.core.UpdateCard(t.Context(), humanActor, card.ID, kanban.UpdateCardInput{Branch: &branch, TargetBranch: "main", BaseSHA: base, Version: &card.Version}); err != nil {
		t.Fatal(err)
	}
	reviewer := int64(0)
	for _, e := range b.Engineers {
		if e.Kind == kanban.EngineerReview {
			reviewer = e.ID
		}
	}
	if reviewer == 0 {
		t.Fatal("missing reviewer")
	}
	session := s.agent(t, "baseline-reviewer")
	ok(t, session, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": reviewer})
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "baseline-reviewer"}
	detail, err := s.core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	tool, err := mcpapi.NewResultTool(json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"]}`), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	stale := false
	tool.ScopeAcceptance(s.core, card.ID, actor, kanban.NewAcceptanceFence(detail, actor), func(context.Context) error {
		if stale {
			return kanban.ErrNotHolder
		}
		return nil
	})
	tool.BindAcceptanceTarget(func(context.Context) (string, bool, error) { return head, false, nil })
	srv := httptest.NewServer(tool.Handler())
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "baseline", Version: "1"}, nil)
	scoped, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer scoped.Close()
	deny := func(name string, args map[string]any) {
		t.Helper()
		r, err := scoped.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err == nil && !r.IsError {
			t.Fatalf("unexpected success %s: %+v", name, r)
		}
	}
	criterion := map[string]any{"id": "route", "assertion": "route and known baseline diagnostics"}
	ok(t, scoped, "put_acceptance_criterion", map[string]any{"card_id": card.ID, "criterion": criterion})
	record := func(key, revision, params, script string, baseline bool) (any, []string) {
		t.Helper()
		target := map[string]any{"revision": revision, "environment": "isolated", "binary": "go-test", "parameters": params}
		scope := map[string]any{"criterion_id": "route", "assertion": criterion["assertion"], "target": target}
		in := map[string]any{"card_id": card.ID, "request_id": key, "revision": revision, "environment": "isolated", "command": "unit", "scope": "route", "acceptance": scope}
		if baseline {
			in["baseline_comparison"] = true
		}
		run := ok(t, scoped, "start_test_run", in).Data
		if run["revision"] != revision {
			t.Fatalf("fixed baseline/current worktree binding changed: %v", run)
		}
		cmd := exec.CommandContext(t.Context(), "sh", "-c", script)
		output, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil {
			t.Fatal(err)
		}
		exit := cmd.ProcessState.ExitCode()
		ok(t, scoped, "finish_test_run", map[string]any{"card_id": card.ID, "run_id": run["id"], "exit_code": exit})
		outcome := "failed"
		if exit == 0 {
			outcome = "passed"
		}
		proof := items(t, ok(t, scoped, "record_acceptance_evidence", map[string]any{"card_id": card.ID, "source_body": key + " actual output: " + string(output), "evidence": []map[string]any{{"scope": scope, "run_id": run["id"], "outcome": outcome}}}).Data, "evidence")[0]
		return proof["comment_id"], strings.Split(strings.TrimSpace(string(output)), "\n")
	}
	failed, td := record("target", head, "full", "printf 'pkg A\\npkg B\\npkg B\\n'; exit 1", false)
	bas, bd := record("baseline", base, "full", "printf 'pkg B\\npkg A\\npkg B\\n'; exit 1", true)
	pass, _ := record("route", head, "focused", "printf 'route OK\\n'; exit 0", false)
	input := map[string]any{"failed_evidence_id": failed, "baseline_evidence_id": bas, "passing_evidence_id": pass, "target_diagnostics": td, "baseline_diagnostics": bd, "reason": "machine command diagnostics preserved in each source comment"}
	input["card_id"] = other.ID
	deny("classify_baseline_failure", input)
	delete(input, "card_id")
	stale = true
	deny("classify_baseline_failure", input)
	stale = false
	input["baseline_diagnostics"] = []string{"pkg A", "pkg A", "pkg B"}
	deny("classify_baseline_failure", input)
	input["baseline_diagnostics"] = bd
	got := ok(t, scoped, "classify_baseline_failure", input).Data
	if got["provenance"] != "reviewer-reported" || got["diagnostic_count"] != float64(3) {
		t.Fatal(got)
	}
	ctx := t.Context()
	d, err := s.core.GetCardDetail(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.core.AddFencedReviewApproval(ctx, actor, card.ID, "independent review\nSlate review: "+base[:6]+".."+head[:6], d.Version, d.ClaimEngineerID, kanban.DispatchFeedbackDigest(d.Comments, actor.Name), base, head, false); err != nil {
		t.Fatal(err)
	}
}
