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
	"sync"
	"testing"
	"time"
	"uuid"
)

// Actual scheduler/SQLite/Core/scoped MCP/Git path; only the provider is a
// deterministic fake. A normal card has two calls; a clarification adds
// the dedicated read-only dialogue turns, then a normal independent verdict.
func TestDualDesktopWorkflowWithPeerAndMerge(t *testing.T) {
	for _, mode := range []string{"normal", "clarification", "clarification-recover", "defect", "peer-repair"} {
		t.Run(mode, func(t *testing.T) {
			clarify := mode == "clarification" || mode == "clarification-recover"
			ask := clarify || mode == "peer-repair"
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
			var devCount, revCount, peerDevCount, peerRevCount int
			peerProvider := filepath.Join(t.TempDir(), "native-peer.json")
			paths := map[bool]string{}
			ids := map[bool]string{}
			run := dispatchRun{core: core, sessions: t.TempDir(), structuredReceipts: true, host: func(ctx context.Context, _ dispatchProfile, dir, prompt string, readOnly bool, s dispatchSession) (dispatchReply, error) {
				if !s.dual {
					t.Fatal("mode not pinned at product dispatch")
				}
				role := s.reviewReceipt
				if id := ids[role]; id != "" {
					if p, e := s.priorThread(); e != nil || p != id || s.dir != paths[role] {
						t.Fatal("role lost identity")
					}
					if !s.peerOnly && !strings.Contains(prompt, "same-role resumed task") {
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
				if s.peerOnly {
					if !readOnly || !s.mustResume || s.resultTool.HasAcceptanceScope() || s.resultTool.HasTaskContext() || s.reviewURL != "" {
						t.Fatal("peer clarification gained normal tool authority")
					}
					if role {
						peerRevCount++
						if !strings.Contains(prompt, "The boundary is documented as 42") {
							t.Fatal("answer not delivered to original review thread")
						}
						receipt = map[string]any{"summary": "Understood; normal independent review is still required.", "result": map[string]any{"outcome": "continue_review"}}
					} else {
						peerDevCount++
						if mode == "clarification-recover" {
							if peerDevCount == 1 {
								if !strings.Contains(prompt, "Why is the exact fixture value 42?") {
									t.Fatal("missing initial question")
								}
								raw, _ := json.Marshal(dualFixtureState{Thread: ids[false]})
								if e := os.WriteFile(peerProvider, raw, 0600); e != nil {
									t.Fatal(e)
								}
							} else if strings.Contains(prompt, "Why is the exact fixture value 42?") || !strings.Contains(prompt, "already recorded in the native thread") {
								t.Fatal("old peer input resent")
							}
							exe, e := os.Executable()
							if e != nil {
								t.Fatal(e)
							}
							testMode := []string{"lost-ack", "recover", "normal"}[peerDevCount-1]
							env := append(os.Environ(), "SLATE_DUAL_FIXTURE="+peerProvider, "SLATE_DUAL_CASE="+testMode)
							_, e = runDualCodexTurn(ctx, exe, dir, []string{"-test.run=^TestDualAppServerFixture$"}, env, testDispatchProfile("codex"), prompt, true, s, io.Discard, io.Discard)
							if peerDevCount < 3 {
								cause := errDualTurnUncertain
								if peerDevCount == 2 {
									cause = errDualTurnReconciled
								}
								if !errors.Is(e, cause) {
									t.Fatalf("expected native peer recovery %v, got %v", cause, e)
								}
								return dispatchReply{}, e
							}
							if e != nil {
								t.Fatal(e)
							}
						} else if !strings.Contains(prompt, "Why is the exact fixture value 42?") {
							t.Fatal("question not delivered to original developer thread")
						}
						outcome, text := "answer_peer", "The boundary is documented as 42; no code changes needed."
						if mode == "peer-repair" {
							outcome, text = "needs_work", "Fixture is 41; actual correction and tests require a normal development seat."
						}
						receipt = map[string]any{"summary": text, "result": map[string]any{"outcome": outcome}}
					}
					// Attempting ordinary approval via the one scoped endpoint must be rejected.
					if e := dispatchToolForTest(url, "submit_result", map[string]any{"summary": "fake approval", "result": map[string]any{"outcome": "passed"}}); e == nil {
						t.Fatal("peer tool accepted review verdict")
					}
				} else if role {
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
						if clarify && !strings.Contains(prompt, "The boundary is documented as 42") {
							t.Fatal("developer answer not delivered")
						}
						receipt = map[string]any{"summary": "Independent fixture review", "evidence": "Executed sh fixture-test.sh; output 42 assertion passed", "risks": "None observed", "result": map[string]any{"outcome": "passed", "regression_paths": []string{"fixture-test.sh"}}}
					}
				} else {
					devCount++
					{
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
				if ask {
					active := map[int64]int64{dev.engineer.ID: other.ID}
					var occupied []*kanban.CardDetail
					for _, seat := range board.Engineers {
						if seat.ID == dev.engineer.ID {
							continue
						}
						col := flow.dev
						if seat.Kind == kanban.EngineerReview {
							col = flow.review
						}
						c, e := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Fully occupied normal seat", ColumnID: col})
						if e != nil {
							t.Fatal(e)
						}
						a := kanban.Actor{Kind: kanban.ActorAgent, Name: seat.Name}
						held, e := core.ClaimCard(ctx, a, c.ID, kanban.ClaimCardInput{EngineerID: seat.ID})
						if e != nil {
							t.Fatal(e)
						}
						occupied = append(occupied, held)
						active[seat.ID] = c.ID
					}
					var workers sync.WaitGroup
					schedule := dispatchSchedule{active: active}
					done := make(chan int64, 1)
					pulse := func(expected int64) {
						t.Helper()
						snap, e := core.BoardSnapshot(ctx, board.ID)
						if e != nil {
							t.Fatal(e)
						}
						schedule.boards = []dispatchBoard{{snapshot: snap, flow: flow}}
						run.launchPeerLanes(ctx, &schedule, &workers, done)
						if !schedule.peerActive[card.ID] {
							t.Fatal("peer lane queued behind occupied normal seats")
						}
						// Multiple dispatch wakeups cannot schedule another goroutine for the card.
						run.launchPeerLanes(ctx, &schedule, &workers, done)
						select {
						case id := <-done:
							if id != card.ID {
								t.Fatal(id)
							}
						case <-time.After(10 * time.Second):
							t.Fatal("peer dialogue did not start/complete immediately")
						}
						delete(schedule.peerActive, card.ID)
						workers.Wait()
						got, e := core.GetCardDetail(ctx, card.ID)
						if e != nil || got.ColumnID != expected || got.ClaimActive {
							t.Fatalf("peer result: %+v %v", got, e)
						}
						checkOther()
						for _, before := range occupied {
							after, e := core.GetCardDetail(ctx, before.ID)
							if e != nil || after.Version != before.Version || after.ClaimEngineerID != before.ClaimEngineerID || !after.ClaimActive {
								t.Fatal("busy ordinary lease changed")
							}
						}
					}
					if clarify {
						if mode == "clarification-recover" {
							for range 2 {
								pulse(flow.dev)
								parked, e := core.GetCardDetail(ctx, card.ID)
								if e != nil || parked.PeerLane == nil || parked.PeerLane.Owner != "" {
									t.Fatalf("uncertain peer not durably released: %+v %v", parked, e)
								}
								time.Sleep(max(0, time.Until(time.UnixMilli(parked.PeerLane.RetryAtMS))) + 30*time.Millisecond)
								// A replacement scheduler contains no in-memory peer bookkeeping.
								schedule = dispatchSchedule{active: active}
							}
						}
						pulse(flow.review)
						pulse(flow.review)
						if mode == "clarification-recover" {
							var observed dualFixtureState
							raw, e := os.ReadFile(peerProvider)
							if e != nil || json.Unmarshal(raw, &observed) != nil || observed.Count != 2 || strings.Contains(observed.Prompt, "Why is the exact fixture value 42?") {
								t.Fatalf("duplicate native message: %+v %v", observed, e)
							}
						}
					} else {
						pulse(flow.dev)
					}
					for _, held := range occupied {
						if _, e = core.ReleaseCard(ctx, kanban.Actor{Kind: kanban.ActorAgent, Name: held.ClaimedBy}, held.ID); e != nil {
							t.Fatal(e)
						}
					}
				}
				if _, e = core.ReleaseCard(ctx, dev.actor(), other.ID); e != nil {
					t.Fatal(e)
				}
				if !clarify {
					handle(dev, flow.review)
				}
				handle(rev, flow.done)
			} else {
				handle(rev, flow.done)
				checkOther()
				if _, e = core.ReleaseCard(ctx, dev.actor(), other.ID); e != nil {
					t.Fatal(e)
				}
			}
			if ids[true] == ids[false] || devCount != 1+btoi(repair) || revCount != 1+btoi(ask || repair) || peerDevCount != btoi(ask)+2*btoi(mode == "clarification-recover") || peerRevCount != btoi(clarify) {
				t.Fatalf("requests dev=%d review=%d peerDev=%d peerReview=%d", devCount, revCount, peerDevCount, peerRevCount)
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
