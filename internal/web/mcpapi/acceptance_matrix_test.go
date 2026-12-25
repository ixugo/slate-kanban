package mcpapi_test

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http/httptest"
	"os/exec"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
	"strings"
	"testing"
)

func TestAcceptanceMatrixMCPRoundTrip(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "MATRIX")
	card := s.card(t, b, b.doing, "验证配置")
	sess := s.agent(t, "matrix")
	ok(t, sess, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": b.Engineers[0].ID})
	criterion := map[string]any{"id": "config", "assertion": "默认配置可加载"}
	ok(t, sess, "put_acceptance_criterion", map[string]any{"card_id": card.ID, "criterion": criterion})
	target := map[string]any{"revision": strings.Repeat("a", 40), "environment": "isolated", "binary": "not-applicable", "parameters": "fixture"}
	scope := map[string]any{"criterion_id": "config", "assertion": "默认配置可加载", "target": target}
	run := ok(t, sess, "start_test_run", map[string]any{"card_id": card.ID, "request_id": "config", "revision": target["revision"], "environment": target["environment"], "command": "unit", "scope": "config", "acceptance": scope}).Data
	ok(t, sess, "finish_test_run", map[string]any{"card_id": card.ID, "run_id": run["id"], "exit_code": 0})
	proof := map[string]any{"card_id": card.ID, "source_body": "实际加载默认配置成功，关键字段符合断言", "evidence": []map[string]any{{"scope": scope, "outcome": "passed", "run_id": run["id"]}}}
	ok(t, sess, "record_acceptance_evidence", proof)
	ok(t, sess, "record_acceptance_evidence", proof)
	result := ok(t, sess, "get_acceptance_matrix", map[string]any{"card_id": card.ID, "target": target}).Data
	m := items(t, result, "items")
	if len(m) != 1 || m[0]["development"].(map[string]any)["state"] != "valid" || m[0]["review"].(map[string]any)["state"] != "unknown" {
		t.Fatalf("MCP 验收结果错误: %v", result)
	}
	if _, exists := result["history"]; exists {
		t.Fatalf("日常读不应返回完整历史: %v", result)
	}
}

func TestScopedAcceptanceMatrixMCP(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "SCOPE")
	card := s.card(t, b, b.doing, "验证配置")
	other := s.card(t, b, b.doing, "另一任务")
	sess := s.agent(t, "matrix")
	ok(t, sess, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": b.Engineers[0].ID})
	tool, err := mcpapi.NewResultTool(json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"]}`), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	stale := false
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "matrix"}
	detail, err := s.core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	tool.ScopeAcceptance(s.core, card.ID, actor, kanban.NewAcceptanceFence(detail, actor), func(context.Context) error {
		if stale {
			return kanban.ErrNotHolder
		}
		return nil
	})
	srv := httptest.NewServer(tool.Handler())
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "scoped", Version: "1"}, nil)
	scoped, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer scoped.Close()
	criterion := map[string]any{"id": "config", "assertion": "默认配置可加载"}
	deny := func(name string, args map[string]any) {
		t.Helper()
		r, err := scoped.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err == nil && !r.IsError {
			t.Fatalf("unexpected success on %s: %+v", name, r)
		}
	}
	deny("put_acceptance_criterion", map[string]any{"card_id": other.ID, "criterion": criterion})
	ok(t, scoped, "put_acceptance_criterion", map[string]any{"card_id": card.ID, "criterion": criterion})
	target := map[string]any{"revision": strings.Repeat("a", 40), "environment": "isolated", "binary": "not-applicable", "parameters": "fixture"}
	scope := map[string]any{"criterion_id": "config", "assertion": "默认配置可加载", "target": target}
	run := ok(t, scoped, "start_test_run", map[string]any{"card_id": card.ID, "request_id": "config", "revision": target["revision"], "environment": "isolated", "command": "unit", "scope": "config", "acceptance": scope}).Data
	ok(t, scoped, "finish_test_run", map[string]any{"card_id": card.ID, "run_id": run["id"], "exit_code": 0})
	ok(t, scoped, "record_acceptance_evidence", map[string]any{"card_id": card.ID, "source_body": "配置字段实测符合断言", "evidence": []map[string]any{{"scope": scope, "outcome": "passed", "run_id": run["id"]}}})
	result := ok(t, scoped, "get_acceptance_matrix", map[string]any{"card_id": card.ID, "target": target}).Data
	matrix := items(t, result, "items")
	if len(matrix) != 1 || matrix[0]["development"].(map[string]any)["state"] != "valid" {
		t.Fatalf("invalid evidence: %v", result)
	}
	batchScope := map[string]any{"criterion_id": "batch", "assertion": "批量独立断言", "target": target}
	batchStart := map[string]any{"card_id": card.ID, "runs": []map[string]any{{"request_id": "batch", "command": "unit", "scope": "batch", "acceptance": batchScope, "additional_acceptance": []map[string]any{{"id": "suite-second", "assertion": "第二个实际 suite 断言"}}}}}
	foreignStart := map[string]any{"card_id": other.ID, "runs": batchStart["runs"]}
	deny("start_acceptance_batch", foreignStart)
	batchRun := items(t, ok(t, scoped, "start_acceptance_batch", batchStart).Data, "runs")[0]
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "test 1 = 1 && test 2 = 2")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	batchFinish := map[string]any{"card_id": card.ID, "source_body": "实际执行两个断言的同一命令，均通过", "runs": []map[string]any{{"run_id": batchRun["run_id"], "exit_code": cmd.ProcessState.ExitCode(), "scope": batchScope, "outcome": "passed", "additional_evidence": []map[string]any{{"criterion_id": "suite-second", "assertion": "第二个实际 suite 断言", "outcome": "passed"}}}}}
	// The public agent entry cannot finish a scoped desktop run.
	if got := call(t, sess, "finish_acceptance_batch", batchFinish); !got.IsError {
		t.Fatal("public agent finished a desktop run")
	}
	stale = true
	deny("finish_acceptance_batch", batchFinish)
	stale = false
	finished := items(t, ok(t, scoped, "finish_acceptance_batch", batchFinish).Data, "runs")
	if len(finished) != 1 || finished[0]["state"] != "passed" || len(items(t, finished[0], "additional_evidence")) != 1 {
		t.Fatal(finished)
	}
	stale = true
	deny("get_acceptance_matrix", map[string]any{"card_id": card.ID})
	stale = false
	r, err := scoped.CallTool(t.Context(), &mcp.CallToolParams{Name: "submit_result", Arguments: map[string]any{"summary": "done"}})
	if err != nil || r.IsError {
		t.Fatalf("result: %+v %v", r, err)
	}
	deny("get_acceptance_matrix", map[string]any{"card_id": card.ID})
	deny("start_acceptance_batch", batchStart)
	deny("finish_acceptance_batch", batchFinish)
}

func TestAcceptanceTestBatchMCPAtomicAndIdempotent(t *testing.T) {
	s := newStack(t)
	board := s.seed(t, "BATCH")
	card := s.card(t, board, board.doing, "批量测试")
	other := s.card(t, board, board.doing, "另一任务")
	a := s.agent(t, "batch")
	ok(t, a, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": board.Engineers[0].ID})
	target := map[string]any{"revision": strings.Repeat("a", 40), "environment": "isolated", "binary": "not-applicable", "parameters": "fixture"}
	scope := func(id, assertion string) map[string]any {
		return map[string]any{"criterion_id": id, "assertion": assertion, "target": target}
	}
	first, second := scope("first", "first expected pass"), scope("second", "second expected failure")
	start := func(id string, scope map[string]any) map[string]any {
		return map[string]any{"request_id": id, "command": "fixture-test", "scope": id, "acceptance": scope}
	}
	runInput := map[string]any{"card_id": card.ID, "runs": []map[string]any{start("first", first), start("second", second)}}
	started := items(t, ok(t, a, "start_acceptance_batch", runInput).Data, "runs")
	retry := items(t, ok(t, a, "start_acceptance_batch", runInput).Data, "runs")
	if len(started) != 2 || started[0]["run_id"] != retry[0]["run_id"] || started[1]["run_id"] != retry[1]["run_id"] {
		t.Fatal(started, retry)
	}
	// Bounded input and duplicate IDs must not generate additional starts.
	tooMany := make([]map[string]any, 33)
	for i := range tooMany {
		tooMany[i] = start("first", first)
	}
	for _, invalid := range [][]map[string]any{nil, {start("first", first), start("first", first)}, tooMany} {
		if got := call(t, a, "start_acceptance_batch", map[string]any{"card_id": card.ID, "runs": invalid}); !got.IsError {
			t.Fatal("accepted invalid start batch")
		}
	}
	// The batch already registered both criteria. A differing later assertion
	// rolls back an earlier new criterion/run from that same call.
	badStart := map[string]any{"card_id": card.ID, "runs": []map[string]any{start("new", scope("new", "must roll back")), start("conflict", scope("first", "changed assertion"))}}
	if got := call(t, a, "start_acceptance_batch", badStart); !got.IsError {
		t.Fatal("criterion change accepted")
	}
	matrix := items(t, ok(t, a, "get_acceptance_matrix", map[string]any{"card_id": card.ID, "target": target}).Data, "items")
	if len(matrix) != 2 {
		t.Fatal("partial new criterion persisted", matrix)
	}
	runs := items(t, ok(t, a, "get_test_runs", map[string]any{"card_id": card.ID}).Data, "runs")
	if len(runs) != 2 {
		t.Fatal("partial new run persisted", runs)
	}
	// Actually execute the fixture commands AFTER the recorded start.
	var exits [2]int
	cmds := []*exec.Cmd{exec.CommandContext(t.Context(), "sh", "-c", "exit 0"), exec.CommandContext(t.Context(), "sh", "-c", "exit 1")}
	for _, cmd := range cmds {
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	for i, cmd := range cmds {
		err := cmd.Wait()
		if err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		exits[i] = cmd.ProcessState.ExitCode()
	}
	finish := func(i int, scope map[string]any, outcome string) map[string]any {
		return map[string]any{"run_id": started[i]["run_id"], "exit_code": exits[i], "scope": scope, "outcome": outcome}
	}
	body := "Actual shell fixtures: first exited zero, second exited one."
	commentsBefore := items(t, ok(t, a, "get_card", map[string]any{"card_id": card.ID}).Data, "comments")
	badFinish := map[string]any{"card_id": card.ID, "source_body": body, "runs": []map[string]any{finish(0, first, "passed"), finish(1, scope("second", "wrong assertion"), "failed")}}
	if got := call(t, a, "finish_acceptance_batch", badFinish); !got.IsError || !strings.Contains(got.Text, "runs[1]") {
		t.Fatal("mismatched assertion accepted or missing index", got)
	}
	commentsAfter := items(t, ok(t, a, "get_card", map[string]any{"card_id": card.ID}).Data, "comments")
	if len(commentsAfter) != len(commentsBefore) {
		t.Fatal("partial source comment persisted")
	}
	runs = items(t, ok(t, a, "get_test_runs", map[string]any{"card_id": card.ID}).Data, "runs")
	for _, r := range runs {
		if r["state"] != "running" {
			t.Fatal("partial terminal write persisted", r)
		}
	}
	gotMatrix := ok(t, a, "get_acceptance_matrix", map[string]any{"card_id": card.ID, "target": target, "history": true}).Data
	if history, exists := gotMatrix["history"]; exists && history != nil && len(history.([]any)) > 0 {
		t.Fatal("partial acceptance persisted", gotMatrix)
	}
	if bad := call(t, a, "finish_acceptance_batch", map[string]any{"card_id": card.ID, "source_body": body, "runs": []map[string]any{finish(0, first, "passed"), finish(0, first, "passed")}}); !bad.IsError {
		t.Fatal("duplicate finish accepted")
	}
	good := map[string]any{"card_id": card.ID, "source_body": body, "runs": []map[string]any{finish(0, first, "passed"), finish(1, second, "failed")}}
	complete := items(t, ok(t, a, "finish_acceptance_batch", good).Data, "runs")
	repeated := items(t, ok(t, a, "finish_acceptance_batch", good).Data, "runs")
	if len(complete) != 2 || complete[0]["state"] != "passed" || complete[1]["state"] != "failed" || complete[0]["source_comment_id"] != complete[1]["source_comment_id"] || complete[0]["evidence_comment_id"] != repeated[0]["evidence_comment_id"] || complete[1]["evidence_comment_id"] != repeated[1]["evidence_comment_id"] {
		t.Fatal(complete, repeated)
	}
	changed := finish(0, first, "failed")
	changed["exit_code"] = 1
	if bad := call(t, a, "finish_acceptance_batch", map[string]any{"card_id": card.ID, "source_body": body, "runs": []map[string]any{changed}}); !bad.IsError {
		t.Fatal("changed terminal accepted")
	}
	matrix = items(t, ok(t, a, "get_acceptance_matrix", map[string]any{"card_id": card.ID, "target": target}).Data, "items")
	if matrix[0]["development"].(map[string]any)["state"] != "valid" || matrix[1]["development"].(map[string]any)["state"] != "invalid" || matrix[1]["development"].(map[string]any)["evidence"].(map[string]any)["outcome"] != "failed" {
		t.Fatal(matrix)
	}
	// New lease, even same engineer and actor, cannot finish old runs.
	ok(t, a, "release_card", map[string]any{"card_id": card.ID})
	ok(t, a, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": board.Engineers[0].ID})
	if got := call(t, a, "finish_acceptance_batch", good); !got.IsError {
		t.Fatal("prior lease accepted")
	}
	got := call(t, a, "finish_acceptance_batch", map[string]any{"card_id": other.ID, "source_body": body, "runs": []map[string]any{finish(0, first, "passed")}})
	if !got.IsError {
		t.Fatal("cross-card evidence accepted")
	}
}

func TestScopedAcceptanceBatchHostOwnsRevisionAndScope(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "HOST")
	card := s.card(t, b, b.doing, "验证配置")
	sess := s.agent(t, "host")
	ok(t, sess, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": b.Engineers[0].ID})
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "host"}
	detail, err := s.core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	tool, err := mcpapi.NewResultTool(json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"]}`), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	tool.ScopeAcceptance(s.core, card.ID, actor, kanban.NewAcceptanceFence(detail, actor), func(context.Context) error { return nil })
	actual, dirty := strings.Repeat("b", 40), true
	tool.BindAcceptanceTarget(func(context.Context) (string, bool, error) { return actual, dirty, nil })
	srv := httptest.NewServer(tool.Handler())
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "host-bound", Version: "1"}, nil)
	scoped, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer scoped.Close()
	start := func(key string) string {
		t.Helper()
		in := map[string]any{"runs": []map[string]any{{"request_id": key, "command": "go test -v -count=1 ./...", "scope": "full committed suite including seven additional boundaries", "acceptance": map[string]any{"criterion_id": "config", "assertion": "默认配置可加载", "target": map[string]any{"revision": "invented SHA with extra text", "environment": "local macOS", "binary": "not-applicable", "parameters": "fixture"}}}}}
		rows := items(t, ok(t, scoped, "start_acceptance_batch", in).Data, "runs")
		return rows[0]["run_id"].(string)
	}
	finish := func(id string) map[string]any {
		t.Helper()
		return ok(t, scoped, "finish_acceptance_batch", map[string]any{"source_body": "真实命令实际通过", "runs": []map[string]any{{"run_id": id, "exit_code": 0, "outcome": "passed"}}}).Data
	}
	observe := func() map[string]any {
		t.Helper()
		return items(t, ok(t, scoped, "get_acceptance_matrix", map[string]any{"target": map[string]any{"environment": "local macOS", "binary": "not-applicable", "parameters": "fixture"}}).Data, "items")[0]["development"].(map[string]any)
	}
	id := start("dirty")
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "test 1 = 1")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	finish(id)
	proof := observe()
	if proof["state"] != "unknown" {
		t.Fatalf("dirty proof reusable: %v", proof)
	}
	recorded := proof["evidence"].(map[string]any)["scope"].(map[string]any)["target"].(map[string]any)
	if recorded["revision"] != actual || recorded["worktree_dirty"] != true || recorded["environment"] != "local-macOS" {
		t.Fatalf("host did not own identity: %v", recorded)
	}
	dirty = false
	if got := observe(); got["state"] != "invalid" {
		t.Fatalf("dirty proof matched clean commit: %v", got)
	}
	id = start("clean")
	cmd = exec.CommandContext(t.Context(), "sh", "-c", "test 1 = 1")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	finish(id)
	if got := observe(); got["state"] != "valid" {
		t.Fatalf("clean proof not reusable: %v", got)
	}
	id = start("changed")
	dirty = true
	cmd = exec.CommandContext(t.Context(), "sh", "-c", "test 1 = 1")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	out := finish(id)
	if _, ok := out["warning"]; !ok {
		t.Fatalf("changed checkout not disclosed: %v", out)
	}
	dirty = false
	if got := observe(); got["state"] != "blocked" {
		t.Fatalf("changed checkout asserted reusable: %v", got)
	}
}

func TestScopedAcceptanceRetryUsesOriginalTargetWithoutReentry(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "RETRY")
	card := s.card(t, b, b.doing, "retry fixture")
	sess := s.agent(t, "host")
	ok(t, sess, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": b.Engineers[0].ID})
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "host"}
	detail, err := s.core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	tool, err := mcpapi.NewResultTool(json.RawMessage(`{"type":"object"}`), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	tool.ScopeAcceptance(s.core, card.ID, actor, kanban.NewAcceptanceFence(detail, actor), func(context.Context) error { return nil })
	actual, dirty := strings.Repeat("a", 40), false
	tool.BindAcceptanceTarget(func(context.Context) (string, bool, error) { return actual, dirty, nil })
	srv := httptest.NewServer(tool.Handler())
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "retry", Version: "1"}, nil)
	scoped, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer scoped.Close()
	scope := map[string]any{"criterion_id": "cfg", "assertion": "valid key loads configuration", "target": map[string]any{"environment": "isolated", "binary": "not-applicable", "parameters": "normal valid key"}}
	first := items(t, ok(t, scoped, "start_acceptance_batch", map[string]any{"runs": []map[string]any{{"request_id": "initial", "command": "test", "scope": "cfg", "acceptance": scope}}}).Data, "runs")[0]["run_id"].(string)
	fail := exec.CommandContext(t.Context(), "sh", "-c", "test 1 = 2")
	if err := fail.Run(); err == nil {
		t.Fatal("fixture did not fail")
	}
	ok(t, scoped, "finish_acceptance_batch", map[string]any{"source_body": "fixture failed with incorrect key alphabet", "runs": []map[string]any{{"run_id": first, "exit_code": fail.ProcessState.ExitCode(), "outcome": "failed"}}})
	request := map[string]any{"runs": []map[string]any{{"request_id": "fresh", "command": "test", "scope": "cfg", "retry_of_run_id": first}}}
	second := items(t, ok(t, scoped, "start_acceptance_batch", request).Data, "runs")[0]["run_id"].(string)
	if second == first {
		t.Fatal("old run reused")
	}
	retry := items(t, ok(t, scoped, "start_acceptance_batch", request).Data, "runs")[0]["run_id"].(string)
	if retry != second {
		t.Fatal("transport retry allocated another run")
	}
	pass := exec.CommandContext(t.Context(), "sh", "-c", "test 1 = 1")
	if err := pass.Run(); err != nil {
		t.Fatal(err)
	}
	ok(t, scoped, "finish_acceptance_batch", map[string]any{"source_body": "fixture corrected: legal random key; actual assertion passed", "runs": []map[string]any{{"run_id": second, "exit_code": pass.ProcessState.ExitCode(), "outcome": "passed"}}})
	target := scope["target"].(map[string]any)
	result := ok(t, scoped, "get_acceptance_matrix", map[string]any{"target": target, "history": true}).Data
	development := items(t, result, "items")[0]["development"].(map[string]any)
	if development["state"] != "valid" {
		t.Fatalf("exact prior target not recovered: %v", development)
	}

	// A real target change cannot be relabeled as a retry even with the
	// original run ID. The host owns revision and dirty observations.
	retryInput := func(key string) map[string]any {
		return map[string]any{"runs": []map[string]any{{"request_id": key, "command": "test", "scope": "cfg", "retry_of_run_id": first}}}
	}
	actual = strings.Repeat("b", 40)
	if r := call(t, scoped, "start_acceptance_batch", retryInput("wrong-head")); !r.IsError {
		t.Fatal("different observed revision accepted")
	}
	actual = strings.Repeat("a", 40)
	dirty = true
	if r := call(t, scoped, "start_acceptance_batch", retryInput("wrong-dirty")); !r.IsError {
		t.Fatal("different observed dirty state accepted")
	}
	dirty = false
	// Public MCP has no local Git observation capability: it must supply the
	// exact previous actual target, not an omitted or rewritten parameters.
	absent := retryInput("public-absent")
	absent["card_id"] = card.ID
	if r := call(t, sess, "start_acceptance_batch", absent); !r.IsError {
		t.Fatal("public MCP omitted actual target")
	}
	scope["target"].(map[string]any)["revision"] = actual
	targetMap := scope["target"].(map[string]any)
	targetMap["parameters"] = "normal valid key (fixed fixture)"
	public := func(key string) map[string]any {
		return map[string]any{"card_id": card.ID, "runs": []map[string]any{{"request_id": key, "command": "test", "scope": "cfg", "retry_of_run_id": first, "acceptance": scope}}}
	}
	if r := call(t, sess, "start_acceptance_batch", public("public-wrong")); !r.IsError {
		t.Fatal("public MCP changed parameter accepted")
	}
	targetMap["parameters"] = "normal valid key"
	freshPublic := items(t, ok(t, sess, "start_acceptance_batch", public("public-real")).Data, "runs")[0]["run_id"].(string)
	if freshPublic == first || freshPublic == second {
		t.Fatal("public rerun not independently timed")
	}
	real := exec.CommandContext(t.Context(), "sh", "-c", "test 1 = 1")
	if err := real.Run(); err != nil {
		t.Fatal(err)
	}
	ok(t, sess, "finish_acceptance_batch", map[string]any{"card_id": card.ID, "source_body": "independent real recheck; fixture note not identity", "runs": []map[string]any{{"run_id": freshPublic, "exit_code": real.ProcessState.ExitCode(), "outcome": "passed", "scope": scope}}})
}

func TestScopedBatchReferenceOnlyUsesAuthoritativeCriterion(t *testing.T) {
	s := newStack(t)
	b := s.seed(t, "REF")
	card := s.card(t, b, b.doing, "验证配置")
	other := s.card(t, b, b.doing, "另一任务")
	sess := s.agent(t, "ref")
	ok(t, sess, "claim_card", map[string]any{"card_id": card.ID, "engineer_id": b.Engineers[0].ID})
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "ref"}
	for _, c := range []map[string]any{{"id": "first", "assertion": "真实完整断言一"}, {"id": "second", "assertion": "真实完整断言二"}} {
		ok(t, sess, "put_acceptance_criterion", map[string]any{"card_id": card.ID, "criterion": c})
	}
	detail, e := s.core.GetCardDetail(t.Context(), card.ID)
	if e != nil {
		t.Fatal(e)
	}
	tool, e := mcpapi.NewResultTool(json.RawMessage(`{"type":"object"}`), func(context.Context, json.RawMessage) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	stale := false
	tool.ScopeAcceptance(s.core, card.ID, actor, kanban.NewAcceptanceFence(detail, actor), func(context.Context) error {
		if stale {
			return kanban.ErrNotHolder
		}
		return nil
	})
	tool.CompactAcceptanceMatrix(false)
	server := httptest.NewServer(tool.Handler())
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "reference-fixture", Version: "1"}, nil)
	scoped, e := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer scoped.Close()
	target := map[string]any{"revision": strings.Repeat("a", 40), "environment": "isolated", "binary": "not-applicable", "parameters": "fixture"}
	start := func(id, assertion string, cardID int64) map[string]any {
		scope := map[string]any{"criterion_id": id, "target": target}
		if assertion != "" {
			scope["assertion"] = assertion
		}
		return map[string]any{"card_id": cardID, "runs": []map[string]any{{"request_id": "ref-run", "command": "unit", "scope": "fixture", "acceptance": scope, "additional_acceptance": []map[string]any{{"id": "second"}}}}}
	}
	deny := func(name string, args map[string]any) {
		t.Helper()
		res, e := scoped.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if e == nil && !res.IsError {
			t.Fatalf("expected rejection: %s %+v", name, res)
		}
	}
	read := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, e := scoped.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if e != nil || res.IsError || res.StructuredContent != nil || len(res.Content) != 1 {
			t.Fatalf("expected compact text result: %s %v %+v", name, e, res)
		}
		var data map[string]any
		if e = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &data); e != nil {
			t.Fatal(e)
		}
		return data
	}
	deny("start_acceptance_batch", start("unknown", "", card.ID))
	deny("start_acceptance_batch", start("first", "改写断言", card.ID))
	deny("start_acceptance_batch", start("first", "", other.ID))
	docs := read("start_acceptance_batch", start("first", "", card.ID))
	run := items(t, docs, "runs")[0]["run_id"]
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "test 1 = 1 && test 2 = 2")
	if e = cmd.Run(); e != nil {
		t.Fatal(e)
	}
	finish := func(id, assertion string) map[string]any {
		ev := map[string]any{"criterion_id": id, "outcome": "passed"}
		if assertion != "" {
			ev["assertion"] = assertion
		}
		return map[string]any{"source_body": "真实两个检查退出0", "runs": []map[string]any{{"run_id": run, "exit_code": cmd.ProcessState.ExitCode(), "outcome": "passed", "additional_evidence": []map[string]any{ev}}}}
	}
	deny("finish_acceptance_batch", finish("unknown", ""))
	deny("finish_acceptance_batch", finish("second", "改写第二断言"))
	stale = true
	deny("finish_acceptance_batch", finish("second", ""))
	stale = false
	finished := read("finish_acceptance_batch", finish("second", ""))
	if items(t, finished, "runs")[0]["state"] != "passed" {
		t.Fatal(finished)
	}
	matrix, e := s.core.GetAcceptanceMatrix(t.Context(), card.ID, &kanban.AcceptanceTarget{Revision: strings.Repeat("a", 40), Environment: "isolated", Binary: "not-applicable", Parameters: "fixture"})
	if e != nil {
		t.Fatal(e)
	}
	if len(matrix.Items) != 2 {
		t.Fatal(matrix)
	}
	for _, item := range matrix.Items {
		if item.Development.State != "valid" || item.Development.Evidence.Scope.Assertion != item.Assertion {
			t.Fatalf("authority not preserved: %+v", item)
		}
	}
}
