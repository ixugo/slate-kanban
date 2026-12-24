//go:build darwin || linux

package desktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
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
		{"ready", false, true, "ready"}, {"failed", true, true, "failed"}, {"waiting", true, true, "waiting"},
		{"wrong_session", false, false, "ready"}, {"nested_result", false, false, "ready"}, {"no_acceptance", false, false, "ready"}, {"native_provider_error_no_submission", false, false, "ready"}, {"native_empty_no_submission", false, false, "ready"}, {"unsuccessful_exit", false, false, "ready"},
		{"inherited_pipe", false, true, "ready"}, {"slow_clean_exit", false, true, "ready"}, {"wrong_session_exit0", false, false, "ready"}, {"user_cancel", false, false, "ready"}, {"feedback_change", false, false, "ready"}, {"lease_change", false, false, "ready"}, {"optional_result", false, true, "ready"}, {"aborted_result", false, false, "ready"}, {"fork_race", false, true, "ready"}, {"reparented_child", false, true, "ready"}, {"leader_hangup", false, false, "ready"},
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
sys.stdin.read()
session=argv[argv.index('--session-id')+1] if '--session-id' in argv else argv[argv.index('--resume')+1]
url=json.loads(argv[argv.index('--mcp-config')+1])['mcpServers']['slate']['url']
(p/'calls').write_text((p/'calls').read_text()+'x' if (p/'calls').exists() else 'x')
(p/'identity').write_text(str(os.getpid())+' '+str(os.getpgid(0))+' '+str(os.getsid(0)))
r=dict(version=2,outcome=outcome,summary='Actual test result',solution='',evidence='Verified fixture evidence',risks='',preview='',task_items=None,blockers=None,replies=None,return_kind=None,delivery_scope=None,regression=None,screenshots=None,tests=None,decision_replies=None,runtime_screenshot_deferral=None)
if outcome=='ready':
 pathlib.Path('fixture.txt').write_text('actual change')
 r.update(task_items=[dict(text='Implement',done=True)],delivery_scope=dict(kind='full',unverified=None,follow_up_of=None,regression_of=None,verifies=None))
if outcome=='failed':r.update(blockers=[dict(id='R1-01',text='Verified real defect')],return_kind='defect')
if case not in ('no_acceptance','native_provider_error_no_submission','native_empty_no_submission'):
 req=urllib.request.Request(url,json.dumps(dict(jsonrpc='2.0',id=1,method='tools/call',params=dict(name='submit_result',arguments=r))).encode(),{'Content-Type':'application/json','Accept':'application/json, text/event-stream'})
 data=json.load(urllib.request.urlopen(req));assert not data['result'].get('isError'),data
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
if case=='inherited_pipe':time.sleep(1.25)
result=dict(type='result',subtype='success',is_error=False,session_id=session,result='Actual completed assistant text')
if case=='native_provider_error_no_submission':result.update(subtype='error_during_execution',is_error=True,result='')
if case=='native_empty_no_submission':result.update(result='')
if case=='optional_result':result.pop('result');result['terminal_reason']='completed'
if case=='aborted_result':result['terminal_reason']='aborted_tools'
if case in ('wrong_session','wrong_session_exit0'):result['session_id']='12345678-1234-4234-8234-123456789abc'
if case=='nested_result':result=dict(type='assistant',message=dict(content=[dict(type='text',text=json.dumps(result))]))
print(json.dumps(result),flush=True)
(p/'terminal').write_text('yes')
if case=='inherited_pipe':sys.exit(0)
if case in ('wrong_session_exit0','aborted_result'):
 child.terminate();child2.terminate();child.wait();child2.wait();sys.exit(0)
child.wait();child2.wait()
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
			if tc.name == "slow_clean_exit" {
				budget = 25 * time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			defer cancel()
			run := dispatchRun{core: core, sessions: t.TempDir(), host: localDispatchHost, structuredReceipts: true, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
				return dispatchReply{}, nil
			}}
			job := dispatchJob{id: card.ID, boardID: board.ID, review: tc.review, engineer: engineer, profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
			if tc.name == "user_cancel" || tc.name == "feedback_change" || tc.name == "lease_change" {
				go func() {
					for ctx.Err() == nil {
						if _, err := os.Stat(filepath.Join(fixture, "terminal")); err == nil {
							if tc.name == "user_cancel" {
								cancel()
							} else if tc.name == "lease_change" {
								_, _ = core.ReleaseCard(t.Context(), job.actor(), card.ID)
							} else {
								_, _ = core.AddComment(t.Context(), human, card.ID, "New user feedback while closing")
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
			if string(calls) != "x" || got.ClaimActive {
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
				if tc.name == "slow_clean_exit" {
					maxElapsed = 20 * time.Second
				}
				if err != nil || got.ColumnID != want || !strings.Contains(body, "isolated child process") || !strings.Contains(body, "Actual test result") || elapsed < 0 || elapsed >= maxElapsed {
					t.Fatalf("no bounded actual handoff: %v col=%d want=%d comment=%q elapsed=%s", err, got.ColumnID, want, body, elapsed)
				}
			} else if err == nil || got.ColumnID != flow.dev || strings.Contains(body, "Actual test result") {
				t.Fatalf("unconfirmed execution moved card: %v col=%d comment=%q", err, got.ColumnID, body)
			}
			if tc.name == "no_acceptance" || tc.name == "native_provider_error_no_submission" || tc.name == "native_empty_no_submission" {
				if !errors.Is(err, errHostNativeResultMissing) || errors.Is(err, errHostTerminalUnconfirmed) || !strings.Contains(body, "No accepted MCP receipt") || strings.Contains(body, "The accepted MCP receipt") {
					t.Fatalf("missing receipt incorrectly attributed to accepted MCP: %v %q", err, body)
				}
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
			}
			if tc.name == "leader_hangup" && !strings.Contains(err.Error(), "hangup") {
				t.Fatalf("actual SIGHUP cause not retained: %v", err)
			}
		})
	}
}
