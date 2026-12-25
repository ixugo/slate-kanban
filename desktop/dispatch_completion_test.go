//go:build darwin || linux

package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

func TestNativeCompletionCleansOnlyOwnedChildrenAndPreservesHandoff(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("fixture requires Python")
	}
	for _, tc := range []struct {
		name             string
		review, accepted bool
		outcome          string
	}{
		{"quiet_then_submit", false, true, "ready"}, {"natural_cleanup", false, true, "ready"}, {"active_after_diagnostic", false, true, "ready"}, {"compact_then_submit", false, true, "ready"}, {"compact_resume", false, true, "ready"}, {"compact_stop", false, false, "ready"}, {"missing_no_session", false, false, "ready"}, {"missing_feedback", false, false, "ready"}, {"compact_cancel", false, false, "ready"}, {"ready", false, true, "ready"}, {"failed", true, true, "failed"}, {"waiting", true, true, "waiting"},
		{"wrong_session", false, true, "ready"}, {"nested_result", false, true, "ready"}, {"no_acceptance", false, false, "ready"}, {"native_provider_error_no_submission", false, false, "ready"}, {"native_intermediate_error_with_acceptance", false, true, "ready"}, {"native_empty_no_submission", false, false, "ready"}, {"unsuccessful_exit", false, false, "ready"},
		{"inherited_pipe", false, true, "ready"}, {"slow_clean_exit", false, true, "ready"}, {"wrong_session_exit0", false, true, "ready"}, {"user_cancel", false, false, "ready"}, {"feedback_change", false, false, "ready"}, {"lease_change", false, false, "ready"}, {"optional_result", false, true, "ready"}, {"aborted_result", false, true, "ready"}, {"fork_race", false, true, "ready"}, {"reparented_child", false, true, "ready"}, {"leader_hangup", false, false, "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := t.TempDir()
			t.Setenv("SLATE_COMPLETION_FIXTURE", fixture)
			t.Setenv("SLATE_COMPLETION_CASE", tc.name)
			t.Setenv("SLATE_COMPLETION_OUTCOME", tc.outcome)
			t.Setenv("PATH", fixture+string(os.PathListSeparator)+os.Getenv("PATH"))
			core, human, board, flow := newDispatchTestBoard(t)
			var card *kanban.Card
			var engineer kanban.Engineer
			if tc.review {
				var source string
				card, source = newMergeTestCard(t, core, human, board, flow)
				mergeTestCommit(t, source, "feature.txt", "implementation\n")
				engineer = *board.Engineers[2]
			} else {
				card = createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Native completion fixture", ColumnID: flow.dev})
				engineer = *board.Engineers[0]
			}
			script := `#!/usr/bin/env python3
import os,sys,json,urllib.request,pathlib,subprocess,time,signal
p=pathlib.Path(os.environ['SLATE_COMPLETION_FIXTURE']);case=os.environ['SLATE_COMPLETION_CASE'];outcome=os.environ['SLATE_COMPLETION_OUTCOME'];argv=sys.argv[1:]
prompt=sys.stdin.read()
session=argv[argv.index('--session-id')+1] if '--session-id' in argv else argv[argv.index('--resume')+1]
url=json.loads(argv[argv.index('--mcp-config')+1])['mcpServers']['slate']['url']
(p/'calls').write_text((p/'calls').read_text()+'x' if (p/'calls').exists() else 'x')
calls=len((p/'calls').read_text())
(p/'identity').write_text(str(os.getpid())+' '+str(os.getpgid(0))+' '+str(os.getsid(0)))
r=dict(version=2,outcome=outcome,summary='Actual test result',solution='',evidence='Verified fixture evidence',risks='',preview='',task_items=None,blockers=None,replies=None,return_kind=None,delivery_scope=None,regression=None,screenshots=None,tests=None,decision_replies=None,runtime_screenshot_deferral=None)
if outcome=='ready':
 pathlib.Path('fixture.txt').write_text('actual change')
 r.update(task_items=[dict(text='Implement',done=True)],delivery_scope=dict(kind='full',unverified=None,follow_up_of=None,regression_of=None,verifies=None))
if outcome=='failed':r.update(blockers=[dict(id='R1-01',text='Verified real defect')],return_kind='defect')
if outcome=='waiting':r['review_wait']=dict(external_blockers=[dict(kind='physical_environment',criterion_ids=[],check='Native Office-only synthetic check',observed='Fixture has no native Office')],completed_checks=[],remaining_local_checks=[])
if case=='feedback_change':
 if calls==1:(p/'first-session').write_text(session)
 else:
  assert calls==2 and '--resume' in argv and session==(p/'first-session').read_text() and 'DEVELOPMENT FEEDBACK RECHECK 1/1' in prompt
  r['feedback_ack_ids']=[int((p/'feedback-id').read_text())]
compact=(case in ('compact_then_submit','compact_cancel','compact_stop') or (case=='compact_resume' and calls==1))
if case=='compact_resume' and calls==2:
 assert '--resume' in argv and 'MISSING RECEIPT RECOVERY' in prompt
if compact:
 print(json.dumps(dict(type='result',subtype='success',is_error=False,session_id=session,result='<summary>Actual progress retained.</summary>')),flush=True)
 (p/'terminal').write_text('yes')
 if case in ('compact_resume','compact_stop'):
  # Record harmless exited children for the test's normal cleanup assertions.
  child=subprocess.Popen(['true']);(p/'child.pid').write_text(str(child.pid));child.wait()
  child=subprocess.Popen(['true']);(p/'child2.pid').write_text(str(child.pid));child.wait()
  sys.exit(0)
 if case=='compact_cancel':
  child=subprocess.Popen(['sleep','60']);(p/'child.pid').write_text(str(child.pid))
  child2=subprocess.Popen(['sleep','60']);(p/'child2.pid').write_text(str(child2.pid))
  (p/'cancel-ready').write_text('yes')
  child.wait();child2.wait();sys.exit(0)
 print(json.dumps(dict(type='user',session_id=session,message=dict(role='user',content='<task-notification>background task completed</task-notification>'))),flush=True)
 time.sleep(3)
if case=='quiet_then_submit':time.sleep(3)
if case in ('native_provider_error_no_submission','native_intermediate_error_with_acceptance'):
 print(json.dumps(dict(type='result',subtype='error_during_execution',is_error=True,session_id=session,result='rate_limit_exceeded')),flush=True)
 print(json.dumps(dict(type='user',session_id=session,message=dict(role='user',content='<task-notification>continued work</task-notification>'))),flush=True)

if case not in ('no_acceptance','native_provider_error_no_submission','native_empty_no_submission','missing_no_session','missing_feedback'):
 req=urllib.request.Request(url,json.dumps(dict(jsonrpc='2.0',id=1,method='tools/call',params=dict(name='submit_result',arguments=r))).encode(),{'Content-Type':'application/json','Accept':'application/json, text/event-stream'})
 data=json.load(urllib.request.urlopen(req));assert not data['result'].get('isError') and data['result']['structuredContent']['accepted'],data
if case=='reparented_child':
 code="import subprocess,time,sys; c=subprocess.Popen(['sleep','60']);open(sys.argv[1],'w').write(str(c.pid));time.sleep(1.3)"
 child=subprocess.Popen([sys.executable,'-c',code,str(p/'forked.pids')])
 child.wait();time.sleep(1.05)
elif case=='fork_race':
 code="""import subprocess,time,sys
children=[]
for i in range(6):
 c=subprocess.Popen(['sleep','60']);children.append(c)
 with open(sys.argv[1],'a') as log: log.write(str(c.pid)+'\\n')
 time.sleep(.35)
for c in children:c.wait()
"""
 child=subprocess.Popen([sys.executable,'-c',code,str(p/'forked.pids')])
else:child=subprocess.Popen(['sleep','60'])
(p/'child.pid').write_text(str(child.pid))
child2=subprocess.Popen(['sleep','60']);(p/'child2.pid').write_text(str(child2.pid))
if case=='feedback_change' and calls==1:
 (p/'first-child.pid').write_text(str(child.pid))
 (p/'first-child2.pid').write_text(str(child2.pid))
if case=='inherited_pipe':time.sleep(1.25)
result=dict(type='result',subtype='success',is_error=False,session_id=session,result='Actual completed assistant text')
if case in ('native_provider_error_no_submission','native_intermediate_error_with_acceptance'):result=dict(type='assistant',session_id=session,message=dict(role='assistant',content=[dict(type='text',text='Later normal message')]))
if case=='native_empty_no_submission':result.update(result='')
if case=='optional_result':result.pop('result');result['terminal_reason']='completed'
if case=='aborted_result':result['terminal_reason']='aborted_tools'
if case in ('wrong_session','wrong_session_exit0','missing_no_session'):result['session_id']='12345678-1234-4234-8234-123456789abc'
if case=='nested_result':result=dict(type='assistant',message=dict(content=[dict(type='text',text=json.dumps(result))]))
print(json.dumps(result),flush=True)
(p/('second-terminal' if case=='feedback_change' and calls==2 else 'terminal')).write_text('yes')
if case=='fork_race':time.sleep(2.2)
if case in ('inherited_pipe','fork_race','reparented_child'):sys.exit(0)
if case=='natural_cleanup':time.sleep(6)
if case=='active_after_diagnostic':time.sleep(3)
if case=='missing_feedback':time.sleep(.7)

if case in ('user_cancel','feedback_change','lease_change'):time.sleep(.7)
child.terminate();child2.terminate();child.wait();child2.wait()

if case=='slow_clean_exit':time.sleep(6)
if case=='leader_hangup':os.kill(os.getpid(),signal.SIGHUP)
sys.exit(7 if case=='unsuccessful_exit' else 0)
`
			if err := os.WriteFile(filepath.Join(fixture, "claude"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			unrelated := exec.Command("sleep", "60")
			if err := unrelated.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = unrelated.Process.Kill(); _ = unrelated.Wait() }()
			// A rejected/unconfirmed receipt must never become a handoff; bound the
			// synthetic failure externally rather than wait for the production 90min.
			budget := 6 * time.Second
			if tc.accepted {
				budget = 12 * time.Second
			}
			if tc.name == "slow_clean_exit" || strings.HasPrefix(tc.name, "compact") {
				budget = 25 * time.Second
			}
			parent := t.Context()
			if tc.name != "natural_cleanup" {
				parent = context.WithValue(parent, dispatchCompletionGraceKey{}, 100*time.Millisecond)
			}
			ctx, cancel := context.WithTimeout(parent, budget)
			defer cancel()
			run := dispatchRun{core: core, sessions: t.TempDir(), host: localDispatchHost, structuredReceipts: true, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
				return dispatchReply{}, nil
			}}
			job := dispatchJob{id: card.ID, boardID: board.ID, review: tc.review, engineer: engineer, profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
			if tc.name == "user_cancel" || tc.name == "compact_cancel" || tc.name == "feedback_change" || tc.name == "missing_feedback" || tc.name == "lease_change" {
				go func() {
					for ctx.Err() == nil {
						marker := "terminal"
						if tc.name == "compact_cancel" {
							marker = "cancel-ready"
						}
						if _, err := os.Stat(filepath.Join(fixture, marker)); err == nil {
							if tc.name == "user_cancel" || tc.name == "compact_cancel" {
								cancel()
							} else if tc.name == "lease_change" {
								_, _ = core.ReleaseCard(t.Context(), job.actor(), card.ID)
							} else {
								written, e := core.AddComment(t.Context(), human, card.ID, "New user feedback while closing")
								if tc.name == "feedback_change" && e == nil {
									_ = os.WriteFile(filepath.Join(fixture, "feedback-id"), []byte(strconv.FormatInt(written.Comment.ID, 10)), 0600)
									// Another change after the new valid receipt must not yield a third host or allow stale publication.
									for ctx.Err() == nil {
										if _, e := os.Stat(filepath.Join(fixture, "second-terminal")); e == nil {
											_, _ = core.AddComment(t.Context(), human, card.ID, "Second user feedback while closing")
											break
										}
										time.Sleep(20 * time.Millisecond)
									}
								}
							}
							return
						}
						time.Sleep(20 * time.Millisecond)
					}
				}()
			}
			var block *dispatchBlock
			err := run.handle(ctx, job, &block)
			finished := time.Now()
			got, e := core.GetCardDetail(t.Context(), card.ID)
			if e != nil {
				t.Fatal(e)
			}
			child := readPIDFile(t, filepath.Join(fixture, "child.pid"))
			child2 := readPIDFile(t, filepath.Join(fixture, "child2.pid"))
			waitProcessesGone(t, child, child2)
			if tc.name == "feedback_change" {
				waitProcessesGone(t, readPIDFile(t, filepath.Join(fixture, "first-child.pid")), readPIDFile(t, filepath.Join(fixture, "first-child2.pid")))
				if _, e := os.Stat(filepath.Join(fixture, "second-terminal")); e != nil {
					t.Fatal("valid second native receipt never reached terminal", e)
				}
				found := false
				for _, c := range got.Comments {
					if c.Body == "Second user feedback while closing" {
						found = true
						break
					}
				}
				if !found {
					t.Fatal("second feedback was not actually stored")
				}
			}
			if tc.name == "fork_race" || tc.name == "reparented_child" {
				raw, err := os.ReadFile(filepath.Join(fixture, "forked.pids"))
				if err != nil {
					t.Fatal(err)
				}
				for _, v := range strings.Fields(string(raw)) {
					pid, e := strconv.Atoi(v)
					if e != nil {
						t.Fatal(e)
					}
					waitProcessesGone(t, pid)
				}
			}
			if processGone(unrelated.Process.Pid) {
				t.Fatal("unrelated process was stopped")
			}
			calls, _ := os.ReadFile(filepath.Join(fixture, "calls"))
			wantCalls := "x"
			if tc.name == "feedback_change" || tc.name == "compact_resume" || tc.name == "compact_stop" || tc.name == "no_acceptance" || tc.name == "native_empty_no_submission" || tc.name == "native_provider_error_no_submission" {
				wantCalls = "xx"
			}
			if string(calls) != wantCalls || got.ClaimActive {
				t.Fatalf("calls=%q claim=%v", calls, got.ClaimActive)
			}
			identity, errIdentity := os.ReadFile(filepath.Join(fixture, "identity"))
			fields := strings.Fields(string(identity))
			if errIdentity != nil || len(fields) != 3 || fields[0] != fields[1] || fields[0] != fields[2] {
				t.Fatalf("formal non-TTY Claude did not own its POSIX session and group: %s %v", identity, errIdentity)
			}
			body := lastDesktopComment(got)
			if tc.accepted {
				want := flow.review
				if tc.outcome == "failed" {
					want = flow.dev
				}
				if tc.outcome == "waiting" {
					want = flow.inbox
				}
				// Bound completion from the native frame, not from temporary Git,
				// database or fixture setup. A slow runner cannot hide a stuck
				// shutdown, but is not falsely failed for doing setup slowly.
				terminal, frameErr := os.Stat(filepath.Join(fixture, "terminal"))
				if frameErr != nil {
					t.Fatalf("native terminal frame missing: %v", frameErr)
				}
				elapsed := finished.Sub(terminal.ModTime())
				maxElapsed := 6 * time.Second
				if tc.name == "slow_clean_exit" || tc.name == "natural_cleanup" {
					maxElapsed = 20 * time.Second
				}
				expectedCleanup := tc.name == "inherited_pipe" || tc.name == "fork_race" || tc.name == "reparented_child"
				if tc.name == "active_after_diagnostic" && elapsed < 3*time.Second {
					t.Fatalf("live leader was stopped before natural cleanup: %s", elapsed)
				}
				if err != nil || got.ColumnID != want || (expectedCleanup && !strings.Contains(body, "isolated child process")) || (!expectedCleanup && strings.Contains(body, "isolated child process")) || !strings.Contains(body, "Actual test result") || elapsed < 0 || elapsed >= maxElapsed {
					t.Fatalf("no bounded actual handoff: %v col=%d want=%d comment=%q elapsed=%s", err, got.ColumnID, want, body, elapsed)
				}
			} else if err == nil || got.ColumnID != flow.dev || strings.Contains(body, "Actual test result") {
				t.Fatalf("unconfirmed execution moved card: %v col=%d comment=%q", err, got.ColumnID, body)
			}
			if tc.name == "no_acceptance" || tc.name == "native_empty_no_submission" || tc.name == "compact_stop" || tc.name == "missing_no_session" || tc.name == "native_provider_error_no_submission" {
				if !errors.Is(err, errHostNativeResultMissing) || errors.Is(err, errHostTerminalUnconfirmed) || !strings.Contains(body, "No accepted MCP receipt") || strings.Contains(body, "The accepted MCP receipt") {
					t.Fatalf("missing receipt incorrectly attributed to accepted MCP: %v %q", err, body)
				}
			}
			if tc.name == "native_provider_error_no_submission" &&
				(errors.Is(err, errHostReported) || errors.Is(err, errProviderBackoff) || block == nil || !block.retryAt.IsZero()) {
				t.Fatalf("stale native error controlled scheduling: %v %+v", err, block)
			}
			if (tc.name == "unsuccessful_exit" || tc.name == "leader_hangup") && (!errors.Is(err, errHostCompletionStalled) || !strings.Contains(body, "did not exit normally")) {
				t.Fatalf("abnormal exit not reported: %v %q", err, body)
			}
			if tc.name == "unsuccessful_exit" || tc.name == "no_acceptance" {
				checkpoints, globErr := filepath.Glob(filepath.Join(run.sessions, "*", "*", "development", "claude", "uncommitted-receipt-*", "receipt.json"))
				want := 0
				if tc.name == "unsuccessful_exit" {
					want = 1
				}
				if globErr != nil || len(checkpoints) != want {
					t.Fatalf("private receipt checkpoints=%v, err=%v, want=%d", checkpoints, globErr, want)
				}
				if want == 1 {
					dir := filepath.Dir(checkpoints[0])
					manifest, e := os.ReadFile(filepath.Join(dir, "validated-stage.json"))
					if e != nil {
						t.Fatal(e)
					}
					terminal, e := os.ReadFile(filepath.Join(dir, "unconfirmed-terminal.json"))
					if e != nil {
						t.Fatal(e)
					}
					var cp validatedReceiptCheckpoint
					var status map[string]string
					if json.Unmarshal(manifest, &cp) != nil || json.Unmarshal(terminal, &status) != nil || cp.AttemptID == "" || status["attempt_id"] != cp.AttemptID || status["receipt_sha256"] != cp.ReceiptHash || status["state"] != "native_completion_unconfirmed" || status["reason"] == "" {
						t.Fatalf("terminal diagnostic not linked to exact validated stage: %+v %+v", cp, status)
					}
				}
			}
			if tc.name == "leader_hangup" && !strings.Contains(err.Error(), "hangup") {
				t.Fatalf("actual SIGHUP cause not retained: %v", err)
			}
		})
	}
}

// A child in a different session may retain an inherited pipe. The CLI
// itself has already exited zero; this is not a host crash or evidence
// that the unknown child should be killed. Retain the MCP receipt and
// report the distinct unconfirmed-pipe condition.
func TestAcceptedReceiptOutputPipeTimeoutIsNotHostCrash(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("fixture requires Python")
	}
	tool, err := mcpapi.NewResultTool(json.RawMessage(`{"type":"object","properties":{"outcome":{"type":"string"}},"required":["outcome"]}`), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(tool.Handler())
	defer srv.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_result","arguments":{"outcome":"ready"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	raw, accepted := tool.Accepted()
	if !accepted {
		t.Fatal("fixture did not accept MCP receipt")
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.CommandContext(t.Context(), python, "-c", "import subprocess,sys; p=subprocess.Popen(['sleep','10'],start_new_session=True); open(sys.argv[1],'w').write(str(p.pid))", pidFile)
	cmd.Stdout = new(bytes.Buffer)
	cmd.Stderr = new(bytes.Buffer)
	cmd.WaitDelay = 150 * time.Millisecond
	configureDispatchProcess(cmd)
	configureDispatchCompletionProcess(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitErr, cleaned := newDispatchCompletion(tool, nil).wait(t.Context(), cmd)
	pid := readPIDFile(t, pidFile)
	defer func() {
		if !processGone(pid) {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
		}
	}()
	if !errors.Is(waitErr, exec.ErrWaitDelay) || !errors.Is(waitErr, errHostOutputPipes) ||
		errors.Is(waitErr, errHostRunFailed) || errors.Is(waitErr, errHostNativeResultMissing) ||
		cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 0 || cleaned != 0 || processGone(pid) {
		t.Fatalf("unsafe or misleading classification: err=%v state=%v cleaned=%d childGone=%v", waitErr, cmd.ProcessState, cleaned, processGone(pid))
	}
	saved, ok := tool.Accepted()
	if !ok || !bytes.Equal(raw, saved) {
		t.Fatal("accepted recovery receipt was lost")
	}
}
