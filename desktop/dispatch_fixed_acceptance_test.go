package desktop

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

func TestFixedGoEventsRequireActualPass(t *testing.T) {
	e := fixedGoEvents{terminal: map[string]string{}}
	e.Write([]byte("{\"Action\":\"output\",\"Package\":\"p\",\"Test\":\"Missing\",\"Output\":\"pass\"}\n{\"Action\":\"skip\",\"Package\":\"p\",\"Test\":\"Skipped\"}\n{\"Action\":\"pass\",\"Package\":\"p\",\"Test\":\"Found\"}\n"))
	if e.conclusion([]string{"p/Found"}, new(int(0)), true) != "passed" || e.conclusion([]string{"p/Missing"}, new(int(0)), true) != "blocked" || e.conclusion([]string{"p/Skipped"}, new(int(0)), true) != "blocked" || e.conclusion([]string{"p/Found"}, nil, true) != "blocked" || e.conclusion([]string{"p/Found"}, new(int(0)), false) != "blocked" {
		t.Fatal("unproved test accepted")
	}
}

func TestFixedGoAcceptanceActualScopedRun(t *testing.T) {
	executable, e := exec.LookPath("go")
	if e != nil {
		t.Skip("Go unavailable")
	}
	cache := os.Getenv("GOCACHE")
	if cache == "" {
		b, e := exec.Command(executable, "env", "GOCACHE").Output()
		if e != nil {
			t.Fatal(e)
		}
		cache = string(b[:len(b)-1])
	}
	core, human, board, flow := setupMergeTest(t)
	t.Setenv("GOCACHE", cache)
	card, dir := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, dir, "go.mod", "module fixed-runner.example/test\n\ngo 1.23\n")
	head := mergeTestCommit(t, dir, "proof_test.go", "package test\nimport \"testing\"\nfunc TestProof(t *testing.T){}\nfunc TestSkipped(t *testing.T){t.Skip(\"not executed\")}\n")
	engineer := *board.Engineers[2]
	job := dispatchJob{id: card.ID, boardID: board.ID, engineer: engineer, flow: flow, review: true, project: board.ProjectPath}
	claimed, e := core.ClaimCard(t.Context(), job.actor(), card.ID, kanban.ClaimCardInput{EngineerID: engineer.ID})
	if e != nil {
		t.Fatal(e)
	}
	// Stable explicit criteria; the runner may not mint new assertions.
	a := kanban.AcceptanceCriterion{ID: "actual", Assertion: "Proof test actually passes"}
	b := kanban.AcceptanceCriterion{ID: "absent", Assertion: "Missing test actually passes"}
	if e = core.PutAcceptanceCriterion(t.Context(), job.actor(), card.ID, a); e != nil {
		t.Fatal(e)
	}
	if e = core.PutAcceptanceCriterion(t.Context(), job.actor(), card.ID, b); e != nil {
		t.Fatal(e)
	}
	claimed, e = core.GetCardDetail(t.Context(), card.ID)
	if e != nil {
		t.Fatal(e)
	}
	d := dispatchRun{core: core, sessions: t.TempDir()}
	tool, e := mcpapi.NewResultTool(json.RawMessage(`{"type":"object"}`), func(context.Context, json.RawMessage) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	tool.ScopeAcceptance(core, card.ID, job.actor(), kanban.NewAcceptanceFence(claimed, job.actor()), func(ctx context.Context) error { _, e := d.checkDispatchInputs(ctx, job, claimed); return e })
	tool.ScopeFixedAcceptance(d.fixedGoRunner(t.Context(), core, job, claimed, dir, head, []fixedGoCheck{{GoPath: executable, Assertions: []fixedGoAssertion{{Criterion: a, Tests: []string{"fixed-runner.example/test/TestProof"}}, {Criterion: b, Tests: []string{"fixed-runner.example/test/TestAbsent"}}}}}))
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "fixture"}, nil)
	sess, e := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer sess.Close()
	if e = os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	call := func() *mcp.CallToolResult {
		r, e := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "run_fixed_acceptance", Arguments: map[string]any{}})
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	if !call().IsError {
		t.Fatal("dirty review accepted")
	}
	if e = os.Remove(filepath.Join(dir, "dirty.txt")); e != nil {
		t.Fatal(e)
	}
	if r := call(); r.IsError {
		t.Fatalf("configured real run failed: %v", r)
	}
	if r := call(); r.IsError {
		t.Fatalf("duplicate did not return cached proof: %v", r)
	}
	environment, e := fixedGoEnvironment(t.Context(), executable)
	if e != nil {
		t.Fatal(e)
	}
	matrix, e := core.GetAcceptanceMatrix(t.Context(), card.ID, &kanban.AcceptanceTarget{Revision: head, Environment: environment, Binary: "not-applicable", Parameters: "test -json -count=1 ./..."})
	if e != nil {
		t.Fatal(e)
	}
	states := map[string]string{}
	for _, item := range matrix.Items {
		states[item.ID] = item.Review.State
	}
	if states[a.ID] != "valid" || states[b.ID] != "blocked" {
		t.Fatalf("actual vs absent evidence %v", states)
	}
	runs, e := core.CardTestRuns(t.Context(), card.ID)
	if e != nil || len(runs.Runs) != 1 {
		t.Fatalf("duplicate/missing test run: %+v %v", runs, e)
	}
}

func TestFixedGoAcceptanceActualFailureAndTimeout(t *testing.T) {
	executable, e := exec.LookPath("go")
	if e != nil {
		t.Skip("Go unavailable")
	}
	cache := os.Getenv("GOCACHE")
	if cache == "" {
		b, e := exec.Command(executable, "env", "GOCACHE").Output()
		if e != nil {
			t.Fatal(e)
		}
		cache = strings.TrimSpace(string(b))
	}
	for _, tc := range []struct{ name, body, expected, state string }{
		{"failed", `t.Fatal("actual failure")`, "invalid", "failed"},
		{"timeout", `time.Sleep(20*time.Second)`, "blocked", "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, human, board, flow := setupMergeTest(t)
			t.Setenv("GOCACHE", cache)
			card, dir := newMergeTestCard(t, core, human, board, flow)
			mergeTestCommit(t, dir, "go.mod", "module fixed-runner.example/failure\n\ngo 1.23\n")
			head := mergeTestCommit(t, dir, "proof_test.go", "package failure\nimport (\"testing\";\"time\")\nvar _=time.Second\nfunc TestProof(t *testing.T){"+tc.body+"}\n")
			engineer := *board.Engineers[2]
			job := dispatchJob{id: card.ID, boardID: board.ID, engineer: engineer, flow: flow, review: true, project: board.ProjectPath}
			_, e = core.ClaimCard(t.Context(), job.actor(), card.ID, kanban.ClaimCardInput{EngineerID: engineer.ID})
			if e != nil {
				t.Fatal(e)
			}
			a := kanban.AcceptanceCriterion{ID: "actual", Assertion: "Configured proof actually passes"}
			if e = core.PutAcceptanceCriterion(t.Context(), job.actor(), card.ID, a); e != nil {
				t.Fatal(e)
			}
			claimed, e := core.GetCardDetail(t.Context(), card.ID)
			if e != nil {
				t.Fatal(e)
			}
			d := dispatchRun{core: core, sessions: t.TempDir()}
			run := d.fixedGoRunner(t.Context(), core, job, claimed, dir, head, []fixedGoCheck{{GoPath: executable, Assertions: []fixedGoAssertion{{Criterion: a, Tests: []string{"fixed-runner.example/failure/TestProof"}}}}})
			if _, e = run(t.Context()); e != nil {
				t.Fatal(e)
			}
			environment, e := fixedGoEnvironment(t.Context(), executable)
			if e != nil {
				t.Fatal(e)
			}
			matrix, e := core.GetAcceptanceMatrix(t.Context(), card.ID, &kanban.AcceptanceTarget{Revision: head, Environment: environment, Binary: "not-applicable", Parameters: "test -json -count=1 ./..."})
			if e != nil {
				t.Fatal(e)
			}
			if matrix.Items[0].Review.State != tc.expected {
				t.Fatalf("expected %s, got %+v", tc.expected, matrix.Items[0])
			}
			report, e := core.CardTestRuns(t.Context(), card.ID)
			if e != nil || len(report.Runs) != 1 || report.Runs[0].State != tc.state {
				t.Fatalf("actual process result lost %+v %v", report, e)
			}
			// Changed write fence cannot read/use a cached receipt after human feedback.
			if _, e = core.AddComment(t.Context(), human, card.ID, "New human instructions"); e != nil {
				t.Fatal(e)
			}
			if _, e = run(t.Context()); e == nil {
				t.Fatal("old lease fence accepted cached result")
			}
		})
	}
}
