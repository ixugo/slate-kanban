package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

func TestGuardInitialPayloadIsCompactAndApprovalPreserved(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	c := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "guard comparison", Description: "Keep the published interface compatible.", ColumnID: flow.dev})
	card, err := core.GetCardDetail(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	card.ReviewLoop = &kanban.ReviewLoopState{Total: 4, Count: 2, Targets: []kanban.ReworkItem{{ID: "R4-01", Text: "Actual blocker"}}, Validation: nil}
	card.Comments = append(card.Comments, &kanban.Comment{ID: 10, AuthorKind: "human", Body: "Only change the picker; other interfaces remain unchanged."})
	for i := int64(11); i < 21; i++ {
		card.Comments = append(card.Comments, &kanban.Comment{ID: i, AuthorKind: "agent", Body: fmt.Sprintf("Failure %d: ", i) + strings.Repeat("test evidence detail; ", 350)})
	}
	run := &dispatchRun{core: core}
	n := int64(1000)
	o := int64(200)
	r := int64(700)
	w := int64(100)
	err = core.RecordTokenUsage(t.Context(), &kanban.TokenUsageRun{ID: "00000000-0000-4000-8000-000000000001", BoardID: board.ID, CardID: c.ID, Phase: "review", Host: "codex", StartedAt: time.Now(), TokenUsage: kanban.TokenUsage{InputTokens: &n, OutputTokens: &o, CacheReadTokens: &r, CacheWriteTokens: &w, Source: "codex.turn_completed"}})
	if err != nil {
		t.Fatal(err)
	}
	err = core.RecordTokenUsage(t.Context(), &kanban.TokenUsageRun{ID: "00000000-0000-4000-8000-000000000002", BoardID: board.ID, CardID: c.ID, Phase: "review", Host: "codex", StartedAt: time.Now(), TokenUsage: kanban.TokenUsage{InputTokens: &n, Source: "interim"}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := dispatchCardDataForHost(card)
	if err != nil {
		t.Fatal(err)
	}
	loop, _ := json.Marshal(struct {
		State   *kanban.ReviewLoopState
		Targets []kanban.ReworkItem
	}{card.ReviewLoop, card.ReviewLoop.GuardTargets()})
	input, err := run.buildGuardInput(t.Context(), card)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("initial card/loop JSON bytes old=%d new=%d (not tokens; model-independent fixture)", len(data)+len(loop), len(raw))
	if len(raw)*3 >= len(data)+len(loop) {
		t.Fatal("guard payload unexpectedly large")
	}
	if !strings.Contains(string(raw), card.Comments[0].Body) || !strings.Contains(string(raw), "Actual blocker") || !strings.Contains(string(raw), "Failure 20:") {
		t.Fatal("scope or current evidence missing")
	}
	if input.Usage == nil || input.Usage.Runs != 2 || input.Usage.Ordinary == nil || *input.Usage.Ordinary != 200 || input.Usage.Coverage["ordinary_input_tokens"] != 1 {
		t.Fatalf("actual usage missing or inflated: %+v", input.Usage)
	}
	if slices.IndexFunc(input.Usage.Recent, func(x kanban.GuardUsageRun) bool { return x.Ordinary == nil && x.Output == nil }) < 0 {
		t.Fatal("interim data reported as actual")
	}
	if _, err = guardEvidencePageOf(card, 99999, 0); err == nil {
		t.Fatal("foreign evidence")
	}
	page, err := guardEvidencePageOf(card, 20, 2048)
	if err != nil || !strings.Contains(page, `"next_offset":4096`) {
		t.Fatalf("missing bounded page %s %v", page, err)
	}
}

func TestGuardActualMCPOnlyEvidenceAndDecision(t *testing.T) {
	s := dispatchSession{guardReceipt: true, structuredReceipt: true}
	tool, err := mcpapi.NewResultTool(sessionReceiptSchema(s), func(context.Context, json.RawMessage) error { return nil }, 3)
	if err != nil {
		t.Fatal(err)
	}
	tool.ScopeGuardEvidence(func(_ context.Context, id int64, offset int) (string, error) {
		if id != 44 {
			return "", fmt.Errorf("foreign comment")
		}
		return fmt.Sprintf("actual evidence %d", offset), nil
	})
	url, closeTool, err := serveDispatchTools(tool.Handler())
	if err != nil {
		t.Fatal(err)
	}
	defer closeTool()
	call := func(method string, params any) map[string]any {
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req, _ := http.NewRequestWithContext(t.Context(), "POST", url, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		var out map[string]any
		if e = json.NewDecoder(resp.Body).Decode(&out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	list := call("tools/list", map[string]any{})
	var names []string
	for _, v := range list["result"].(map[string]any)["tools"].([]any) {
		names = append(names, v.(map[string]any)["name"].(string))
	}
	slices.Sort(names)
	if !reflect.DeepEqual(names, []string{"get_guard_evidence", "submit_result"}) {
		t.Fatalf("guard tool expansion: %v", names)
	}
	read := call("tools/call", map[string]any{"name": "get_guard_evidence", "arguments": map[string]any{"comment_id": 44, "offset": 2048}})
	if !strings.Contains(fmt.Sprint(read), "actual evidence 2048") {
		t.Fatalf("lookup failed: %v", read)
	}
	foreign := call("tools/call", map[string]any{"name": "get_guard_evidence", "arguments": map[string]any{"comment_id": 999}})
	if !strings.Contains(fmt.Sprint(foreign), "foreign comment") {
		t.Fatalf("foreign comment exposed: %v", foreign)
	}
	forbidden := call("tools/call", map[string]any{"name": "start_test_run", "arguments": map[string]any{}})
	if _, ok := tool.Accepted(); ok || !strings.Contains(fmt.Sprint(forbidden), "start_test_run") {
		t.Fatalf("unexpected tool action %v", forbidden)
	}
	call("tools/call", map[string]any{"name": "submit_result", "arguments": map[string]any{"action": "inbox", "reason": "No new evidence"}})
	if _, ok := tool.Accepted(); !ok {
		t.Fatal("guard cannot submit decision")
	}
	sealed := call("tools/call", map[string]any{"name": "get_guard_evidence", "arguments": map[string]any{"comment_id": 44}})
	if strings.Contains(fmt.Sprint(sealed), "actual evidence") {
		t.Fatal("read is not sealed after valid decision")
	}
}

func TestGuardActualCLIArgumentsAreIsolated(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	for _, host := range []string{"codex", "claude", "pi", "on-my-pi"} {
		t.Run(host, func(t *testing.T) {
			bin := t.TempDir()
			t.Setenv("HOME", bin)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			script := `#!/bin/sh
case "$*" in
 *"mcp list --json"*)
    name=$(printf '%s\n' "$@" | sed -n 's/^mcp_servers={\(slate_guard_[a-f0-9]*\)=.*/\1/p')
    if [ -z "$name" ]; then printf '%s\n' '[{"name":"unsafe_other","enabled":true}]'; else
      case "$*" in *"mcp_servers.unsafe_other.enabled=false"*) printf '[{"name":"unsafe_other","enabled":false},{"name":"%s","enabled":true}]\n' "$name";; *) exit 1;; esac
    fi
    exit 0;;
esac
printf '%s\n' "$@" > "$HOME/argv"
previous=
for argument do
 if [ "$previous" = "--extension" ]; then cat "$argument" > "$HOME/extension"; fi
 previous="$argument"
done
exit 1
`
			executable := host
			if host == "on-my-pi" {
				executable = "omp"
			}
			if err := os.WriteFile(filepath.Join(bin, executable), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			s := dispatchSession{guardReceipt: true, structuredReceipt: true, resultURL: "http://127.0.0.1:1"}
			tool, err := mcpapi.NewResultTool(sessionReceiptSchema(s), func(context.Context, json.RawMessage) error { return nil }, 3)
			if err != nil {
				t.Fatal(err)
			}
			tool.ScopeGuardEvidence(func(context.Context, int64, int) (string, error) { return "", nil })
			s.resultTool = tool
			p := testDispatchProfile(host)
			p.Effort = "high"
			_, _ = localDispatchHost(t.Context(), p, t.TempDir(), "guard-only fixture", true, s)
			raw, err := os.ReadFile(filepath.Join(bin, "argv"))
			if err != nil {
				t.Fatal(err)
			}
			a := string(raw)
			for _, label := range []string{"get_guard_evidence", "submit_result", "high"} {
				if !strings.Contains(a, label) {
					t.Fatalf("%s missing %q", host, label)
				}
			}
			for _, label := range []string{"dangerously", "read,grep,find,ls", "Read,Glob,Grep", "--resume", "start_acceptance_batch"} {
				if strings.Contains(a, label) {
					t.Fatalf("%s unexpected %q", host, label)
				}
			}
			want := map[string][]string{
				"codex":    {"shell_tool", "plugins", "sandbox_mode=\"read-only\"", "unsafe_other.enabled=false", "--ephemeral"},
				"claude":   {"--restricted", "--disable-slash-commands", "--strict-mcp-config", "--tools\n\n", "--no-session-persistence"},
				"pi":       {"--no-skills", "--no-extensions", "--no-context-files", "--no-builtin-tools", "--no-mcp", "--no-session"},
				"on-my-pi": {"--no-skills", "--no-extensions", "--no-context-files", "--no-rules", "--only-mcp", "--no-session"},
			}
			for _, label := range want[host] {
				if !strings.Contains(a, label) {
					t.Fatalf("%s missing %q: %s", host, label, a)
				}
			}
			if host == "pi" || host == "on-my-pi" {
				ext, e := os.ReadFile(filepath.Join(bin, "extension"))
				if e != nil {
					t.Fatal(e)
				}
				if !strings.Contains(string(ext), `["submit_result","get_guard_evidence"]`) {
					t.Fatalf("extension not exact scoped allowlist: %s", ext)
				}
			}
		})
	}
}
