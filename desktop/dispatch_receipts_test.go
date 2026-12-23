package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

func TestClaudePlanReceiptDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("claude", `#!/bin/sh
cat >/dev/null
echo '[claude-code:unrecognized_model] PRIVATE' >&2
cat "$HOME/receipt"
exit "$EXIT_FIXTURE"
`)
	envelope := func(summary string, failed bool) string {
		raw, _ := json.Marshal(map[string]string{"outcome": "plan", "summary": summary, "items": ""})
		row, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "result": string(raw), "is_error": failed})
		return string(row)
	}
	valid := envelope("PRIVATE 规划", false)
	large := `{"type":"assistant","text":"` + strings.Repeat("x", 1100000) + `"}` + "\n"
	for _, tc := range []struct{ name, output, exit, code, status string }{
		{"large tool output", large + valid + "\n" + large + `{"type":"system"}`, "0", "", "result"},
		{"too long", envelope(strings.Repeat("测", 14001), false), "0", "receipt_too_large", "result"},
		{"no envelope", `{"type":"assistant","result":"PRIVATE 规划"}`, "0", "invalid_envelope", "missing"},
		{"process exit", valid, "1", "nonzero_exit", "result"},
		{"provider error", envelope("PRIVATE 规划", true), "0", "provider_error", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write("receipt", tc.output)
			t.Setenv("EXIT_FIXTURE", tc.exit)
			logs := &dispatchTranscripts{}
			path := filepath.Join(t.TempDir(), "metrics.json")
			logs.initMetrics(path)
			profile := testDispatchProfile("claude")
			ctx, finish := logs.start(t.Context(), dispatchTranscriptKey{1, 2}, "plan", profile)
			reply, err := localDispatchHost(ctx, profile, dir, "PRIVATE", true, dispatchSession{})
			finish(err)
			if dispatchFailureCode(err) != tc.code || (tc.code == "" && (reply.Outcome != "plan" || reply.Items != "" || reply.Summary != "PRIVATE 规划")) || (tc.code != "" && reply.Outcome != "") {
				t.Fatalf("receipt outcome=%q err=%v", reply.Outcome, err)
			}
			rows := logs.metricsSnapshot()
			if len(rows) != 1 || rows[0].FailureCode != tc.code {
				t.Fatalf("metrics %+v", rows)
			}
			p := rows[0].Process
			if p == nil || p.Persistent || p.Envelope != tc.status || p.ExitCode == nil || *p.ExitCode != int(tc.exit[0]-'0') || p.StdoutBytes != int64(len(tc.output)) || p.StderrBytes == 0 {
				t.Fatalf("process %+v", p)
			}
			if b, err := os.ReadFile(path); err != nil || strings.Contains(string(b), "PRIVATE") {
				t.Fatal("metrics missing or contain private output")
			}
		})
	}
}

func TestDispatchBlockedKeepsWorkAndStops(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Implement", ColumnID: flow.dev})
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	const summary = "<!-- slate-delivery:result -->\n不能交付\n<!-- slate-delivery:solution -->\n已修改\n<!-- slate-delivery:evidence -->\n本地验证失败\n<!-- slate-delivery:risks -->\n缺少真实验收环境\n<!-- slate-delivery:preview -->\n无"
	var path string
	calls := 0
	run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, dir, prompt string, readOnly bool, session dispatchSession) (dispatchReply, error) {
		if session.history {
			return historyIDs(), nil
		}
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		calls++
		path = filepath.Join(dir, "wip.txt")
		if err := os.WriteFile(path, []byte("WIP"), 0600); err != nil {
			t.Fatal(err)
		}
		return parseDispatchReplyForBlockedTest(t, summary)
	}}
	var block *dispatchBlock
	err := run.handle(t.Context(), job, &block)
	if !errors.Is(err, errDispatchBlocked) || block == nil || !block.retryAt.IsZero() || calls != 1 {
		t.Fatalf("err=%v block=%+v calls=%d", err, block, calls)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.dev || got.ClaimedBy != "" || !strings.Contains(lastDesktopComment(got), summary) {
		t.Fatalf("blocked card=%+v err=%v", got, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "WIP" || !strings.Contains(mergeTestGit(t, filepath.Dir(path), "status", "--porcelain"), "wip.txt") {
		t.Fatal("unfinished work lost or committed")
	}
}
func parseDispatchReplyForBlockedTest(t *testing.T, summary string) (dispatchReply, error) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"outcome": "blocked", "summary": summary, "items": ""})
	return parseDispatchReply(raw)
}
