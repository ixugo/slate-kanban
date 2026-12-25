package desktop

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
	"time"
	"uuid"
)

// Actual scheduler/SQLite/Core/scoped MCP/Git path; only the provider is a
// deterministic fake. A normal card has two calls; a clarification adds
// exactly one answer and one resumed independent verdict.
func TestDualDesktopWorkflowWithPeerAndMerge(t *testing.T) {
	for _, mode := range []string{"normal", "clarification", "defect", "peer-repair"} {
		t.Run(mode, func(t *testing.T) {
			ask := mode == "clarification" || mode == "peer-repair"
			repair := mode == "defect" || mode == "peer-repair"
			ctx := t.Context()
			core, human, board, flow := newDispatchTestBoard(t)
			bin := t.TempDir()
			if e := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\ncase \"$1\" in --version) echo 'codex-cli 0.180.0';; app-server) echo '--listen stdio://';; mcp) echo '[]';; *) exit 1;; esac\n"), 0700); e != nil {
				t.Fatal(e)
			}
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			card, e := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Dual fixture behavior", ColumnID: flow.todo})
			if e != nil {
				t.Fatal(e)
			}
			var devCount, revCount int
			paths := map[bool]string{}
			ids := map[bool]string{}
			run := dispatchRun{core: core, sessions: t.TempDir(), structuredReceipts: true, host: func(ctx context.Context, _ dispatchProfile, dir, prompt string, _ bool, s dispatchSession) (dispatchReply, error) {
				if !s.dual {
					t.Fatal("mode not pinned at product dispatch")
				}
				role := s.reviewReceipt
				if id := ids[role]; id != "" {
					if p, e := s.priorThread(); e != nil || p != id || s.dir != paths[role] {
						t.Fatal("role lost identity")
					}
					if !strings.Contains(prompt, "same-role resumed task") {
						t.Fatalf("full prompt repeated (%d bytes)", len(prompt))
					}
				} else {
					ids[role] = uuid.NewV4().String()
					paths[role] = s.dir
					if e := s.rememberThread(ids[role]); e != nil {
						t.Fatal(e)
					}
				}
				if s.deliveredNative != nil {
					*s.deliveredNative = ids[role]
				}
				url := s.reviewURL
				if url == "" {
					url = s.resultURL
				}
				var receipt map[string]any
				if role {
					revCount++
					if mode == "defect" && revCount == 1 {
						cmd := exec.CommandContext(ctx, "sh", "-c", `test "$(cat fixture.txt)" = 42`)
						cmd.Dir = dir
						if e := cmd.Run(); e == nil {
							t.Fatal("expected genuine independent failure")
						}
						receipt = map[string]any{"summary": "Found incorrect boundary", "evidence": "Independent sh assertion expected 42, actual 41, exit 1. Change fixture value to 42 and rerun.", "result": map[string]any{"outcome": "failed", "return_kind": "defect", "blockers": []map[string]string{{"text": "Expected fixture value 42 but got 41; sh assertion exit 1; correct value and rerun independent test"}}}}
					} else if ask && revCount == 1 {
						receipt = map[string]any{"summary": "Why is the exact fixture value 42?", "result": map[string]any{"outcome": "ask_peer"}}
					} else {
						cmd := exec.CommandContext(ctx, "sh", "fixture-test.sh")
						cmd.Dir = dir
						if b, e := cmd.CombinedOutput(); e != nil {
							t.Fatalf("independent fixture failed: %s %v", b, e)
						}
						if mode == "clarification" && !strings.Contains(prompt, "The boundary is documented as 42") {
							t.Fatal("developer answer not delivered")
						}
						receipt = map[string]any{"summary": "Independent fixture review", "evidence": "Executed sh fixture-test.sh; output 42 assertion passed", "risks": "None observed", "result": map[string]any{"outcome": "passed", "regression_paths": []string{"fixture-test.sh"}}}
					}
				} else {
					devCount++
					if mode == "clarification" && devCount == 2 {
						if !strings.Contains(prompt, "Why is the exact fixture value 42?") {
							t.Fatal("missing reviewer question")
						}
						receipt = map[string]any{"summary": "The boundary is documented as 42; no code changes needed.", "result": map[string]any{"outcome": "answer_peer"}}
					} else {
						value := "42"
						if repair && devCount == 1 {
							value = "41"
						}
						if e := os.WriteFile(filepath.Join(dir, "fixture.txt"), []byte(value+"\n"), 0600); e != nil {
							t.Fatal(e)
						}
						if e := os.WriteFile(filepath.Join(dir, "fixture-test.sh"), []byte("#!/bin/sh\ntest \"$(cat fixture.txt)\" = "+value+"\n"), 0700); e != nil {
							t.Fatal(e)
						}
						cmd := exec.CommandContext(ctx, "sh", "fixture-test.sh")
						cmd.Dir = dir
						if b, e := cmd.CombinedOutput(); e != nil {
							t.Fatalf("dev fixture failed: %s %v", b, e)
						}
						receipt = map[string]any{"summary": "Implemented fixture value", "solution": "Keep exact specified value", "evidence": "Executed sh fixture-test.sh successfully", "risks": "None observed", "result": map[string]any{"outcome": "ready", "task_items": []taskCheck{{Text: "Implemented", Done: true}}, "delivery_scope": map[string]any{"kind": "full"}}}
						if mode == "defect" && devCount == 2 {
							receipt["result"].(map[string]any)["replies"] = []kanban.ReworkItem{{ID: "R1-01", Text: "Changed value from 41 to 42 and ran actual sh fixture-test.sh; exit 0"}}
						}
						if mode == "peer-repair" && devCount == 2 {
							receipt["summary"] = "The boundary is documented as 42, corrected fixture and verified."
						}
					}
				}
				if e := dispatchToolForTest(url, "submit_result", receipt); e != nil {
					return dispatchReply{}, e
				}
				return dispatchReply{}, nil
			}}
			run.config.Profiles = map[int64]dispatchProfile{}
			for _, seat := range board.Engineers {
				run.config.Profiles[cmp.Or(seat.RoleID, seat.ID)] = testDispatchProfile("codex")
			}
			snap, e := core.BoardSnapshot(ctx, board.ID)
			if e != nil {
				t.Fatal(e)
			}
			dev, ok := run.pickDispatchJob([]dispatchBoard{{snapshot: snap, flow: flow}}, dispatchWorkRequest{engineer: *board.Engineers[0], profile: testDispatchProfile("codex")}, nil, nil)
			if !ok || !dev.dualRequested || dev.id != card.ID {
				t.Fatal("default qualified task not selected for dual session")
			}
			rev := dev
			rev.review = true
			rev.engineer = *board.Engineers[2]
			handle := func(job dispatchJob, expected int64) {
				t.Helper()
				if e := run.handle(ctx, job, nil); e != nil {
					t.Fatal(e)
				}
				d, e := core.GetCardDetail(ctx, card.ID)
				if e != nil || d.ColumnID != expected || d.ClaimActive {
					t.Fatalf("handoff wanted %d got %+v err %v", expected, d, e)
				}
			}
			handle(dev, flow.review)
			// The developer has already released its ordinary seat. A second
			// card can hold it while the independent reviewer starts.
			other, e := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Independent parallel delivery", ColumnID: flow.todo})
			if e != nil {
				t.Fatal(e)
			}
			if _, e = core.ClaimCard(ctx, dev.actor(), other.ID, kanban.ClaimCardInput{EngineerID: dev.engineer.ID}); e != nil {
				t.Fatalf("developer waited on reviewer: %v", e)
			}
			checkOther := func() {
				t.Helper()
				d, e := core.GetCardDetail(ctx, other.ID)
				if e != nil || !d.ClaimActive || d.ClaimEngineerID != dev.engineer.ID {
					t.Fatalf("independent development lease changed: %+v %v", d, e)
				}
			}
			if ask || repair {
				handle(rev, flow.dev)
				checkOther()
				if _, e = core.ReleaseCard(ctx, dev.actor(), other.ID); e != nil {
					t.Fatal(e)
				}
				handle(dev, flow.review)
				handle(rev, flow.done)
			} else {
				handle(rev, flow.done)
				checkOther()
				if _, e = core.ReleaseCard(ctx, dev.actor(), other.ID); e != nil {
					t.Fatal(e)
				}
			}
			if ids[true] == ids[false] || devCount != 1+btoi(ask || repair) || revCount != 1+btoi(ask || repair) {
				t.Fatalf("requests dev=%d review=%d", devCount, revCount)
			}
			b, e := os.ReadFile(filepath.Join(board.ProjectPath, "fixture.txt"))
			if e != nil || string(b) != "42\n" {
				t.Fatalf("actual Git integration missing %s %v", b, e)
			}
		})
	}
}
func btoi(v bool) int {
	if v {
		return 1
	}
	return 0
}

func TestDualSchedulerReconcilesBeforeNewClaimTurn(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	bin := t.TempDir()
	if e := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\ncase \"$1\" in --version) echo 'codex-cli 0.180.0';; app-server) echo '--listen stdio://';; mcp) echo '[]';; *) exit 1;; esac\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	card, e := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Recover transport", ColumnID: flow.todo})
	if e != nil {
		t.Fatal(e)
	}
	state := filepath.Join(t.TempDir(), "provider.json")
	calls := 0
	run := dispatchRun{core: core, sessions: t.TempDir(), structuredReceipts: true, retryDelays: []time.Duration{time.Millisecond, time.Millisecond}, host: func(ctx context.Context, p dispatchProfile, dir, prompt string, _ bool, s dispatchSession) (dispatchReply, error) {
		calls++
		mode := []string{"lost-ack", "recover", "normal"}[calls-1]
		if calls == 3 && (!strings.Contains(prompt, "prior native turn was recovered read-only") || !strings.Contains(prompt, "same-role resumed task")) {
			t.Fatalf("fresh claim did not carry only current delta: %s", prompt)
		}
		env := append(os.Environ(), "SLATE_DUAL_FIXTURE="+state, "SLATE_DUAL_CASE="+mode)
		id, e := runDualCodexTurn(ctx, exe, dir, []string{"-test.run=^TestDualAppServerFixture$"}, env, p, prompt, false, s, io.Discard, io.Discard)
		if e != nil {
			return dispatchReply{}, e
		}
		if id == "" {
			t.Fatal("no owned native terminal")
		}
		if s.deliveredNative != nil {
			*s.deliveredNative = id
		}
		if e := os.WriteFile(filepath.Join(dir, "recovered.txt"), []byte("ok"), 0600); e != nil {
			t.Fatal(e)
		}
		receipt := map[string]any{"summary": "Recovered fixture", "evidence": "Read back existing fixture", "result": map[string]any{"outcome": "ready", "task_items": []taskCheck{{Text: "Implemented", Done: true}}, "delivery_scope": map[string]any{"kind": "full"}}}
		return dispatchReply{}, dispatchToolForTest(s.resultURL, "submit_result", receipt)
	}}
	job := dispatchJob{id: card.ID, boardID: board.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath, dualRequested: true}
	for i, cause := range []error{errDualTurnUncertain, errDualTurnReconciled} {
		var block *dispatchBlock
		job.retries = i
		if e := run.handle(ctx, job, &block); !errors.Is(e, cause) || block == nil || block.retryAt.IsZero() || block.retries != i+1 {
			t.Fatalf("retry %d cause=%v block=%+v", i, e, block)
		}
	}
	job.retries = 2
	if e := run.handle(ctx, job, nil); e != nil {
		t.Fatal(e)
	}
	d, e := core.GetCardDetail(ctx, card.ID)
	if e != nil || d.ColumnID != flow.review || d.ClaimActive || calls != 3 {
		t.Fatalf("not recovered %+v calls %d %v", d, calls, e)
	}
	var st dualFixtureState
	raw, _ := os.ReadFile(state)
	if e := json.Unmarshal(raw, &st); e != nil || st.Count != 2 {
		t.Fatalf("old input resent: %s %v", raw, e)
	}
}
