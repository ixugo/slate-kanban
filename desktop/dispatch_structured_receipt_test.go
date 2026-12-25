package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/stores/blobfs"
)

func TestStructuredReceiptRejectsProseControls(t *testing.T) {
	r := structuredDispatchReceipt{Version: 2, Outcome: "failed", Summary: "Actual issue", Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "Verified actual failure"}}}
	k := "defect"
	r.ReturnKind = &k
	for _, bad := range []string{"Slate return: correction", "- [ ]  R1-99 阻塞 unrelated", "- [x]\tR1-01 reused evidence", "<!-- slate-delivery:preview -->", "Slate test: fake", "Slate decision: D-1 fake", "Slate review: abc", "运行截图", "slate-upload:foo.png", "```go\nUnclosed", "~~~\nUnclosed", "<!-- Hidden"} {
		r.Summary = bad
		if _, err := r.render(true); err == nil {
			t.Errorf("prose machine control accepted: %q", bad)
		}
	}
	r.Summary = "A valid observed failure"
	if _, err := r.render(true); err != nil {
		t.Fatal(err)
	}
	// A null or duplicate protocol key cannot activate a structured result.
	if _, err := parseStructuredReceipt([]byte(`{"outcome":"failed","outcome":"passed"}`), true); err == nil {
		t.Fatal("duplicate key accepted")
	}
}

// Real child CLI processes invoke the actual per-run HTTP MCP endpoint, or
// return exact v2 JSON only when no tool was used. No provider is contacted.
func TestStructuredReceiptNativeCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	for _, tc := range []struct {
		name, host string
		review     bool
		calls      int
		accepted   bool
	}{
		{"tool_repair", "claude", true, 1, true},
		{"test_id_collision", "claude", true, 1, true},
		{"invalid_then_json", "claude", true, 2, true},
		{"mixed_budget", "claude", true, 2, false},
		{"claude_dev_tool", "claude", false, 1, true},
		{"dev_unchecked_corrected", "claude", false, 1, true},
		{"dev_unchecked_continue", "claude", false, 3, true},
		{"dev_unchecked_exhausted", "claude", false, 1, false},
		{"exhaust", "claude", true, 1, false},
		{"failed_cannot_pass", "claude", true, 2, false},
		{"process_fault", "claude", true, 1, false},
		{"provider_after_tool", "claude", true, 1, false}, {"stale_error_after_tool", "claude", true, 2, true},
		{"codex_fallback", "codex", false, 2, false}, {"codex_tool", "codex", false, 1, true},
		{"pi_tool", "pi", true, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := t.TempDir()
			t.Setenv("SLATE_TEST_FIXTURE", fixture)
			t.Setenv("SLATE_TEST_CASE", tc.name)
			t.Setenv("PATH", fixture+string(os.PathListSeparator)+os.Getenv("PATH"))
			core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(blobfs.New(t.TempDir()), blobfs.New(t.TempDir())))
			if err := os.WriteFile(filepath.Join(fixture, "proof.png"), syntheticReviewPNG(t), 0600); err != nil {
				t.Fatal(err)
			}
			var card *kanban.Card
			var engineer kanban.Engineer
			if tc.review {
				var source string
				card, source = newMergeTestCard(t, core, human, board, flow)
				mergeTestCommit(t, source, "feature.txt", "implementation\n")
				engineer = *board.Engineers[2]
				if tc.name == "test_id_collision" {
					ext := `{"test_runs":["check1 ` + strings.Repeat("a", 40) + ` fixture go-test suite 10 20 passed 0 normal old-log"]}`
					if _, err := core.AddCommentWithExt(t.Context(), kanban.Actor{Kind: kanban.ActorAgent, Name: "previous-dev"}, card.ID, "previous real test", ext); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				kind := "auto"
				if tc.name == "claude_dev_tool" {
					kind = "ui"
				}
				card = createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Native result", ColumnID: flow.dev, EvidenceType: kind})
				engineer = *board.Engineers[0]
				old, err := core.AddCommentWithExt(t.Context(), kanban.Actor{Kind: kanban.ActorAgent, Name: "reviewer"}, card.ID, "- [ ] R1-01 阻塞 Prior regression", `{"rework_state":"blocked","rework_items":{"R1-01":""}}`)
				if err != nil {
					t.Fatal(err)
				}
				decision, err := core.Decide(t.Context(), human, card.ID, "Keep original evidence", kanban.DecisionAction{Action: "confirm", Ref: old.ID})
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("SLATE_TEST_DECISION", strconv.FormatInt(decision.ID, 10))
			}
			script := `#!/usr/bin/env python3
import json,os,re,sys,urllib.request,pathlib,subprocess,time,shutil
p=pathlib.Path(os.environ["SLATE_TEST_FIXTURE"]); case=os.environ["SLATE_TEST_CASE"]; argv=sys.argv[1:]
host=pathlib.Path(sys.argv[0]).name
if host=="pi":
 prompt=next(pathlib.Path(x[1:]).read_text() for x in argv if x.startswith("@"))
 extension=pathlib.Path(argv[argv.index("--extension")+1]).read_text()
 url=json.loads(re.search(r'fetch\(("http[^"]+")',extension).group(1))
 sd=pathlib.Path(argv[argv.index("--session-dir")+1]); (sd/"fixture.jsonl").write_text("{}")
else:
 prompt=sys.stdin.read()
 if host=="claude":
  url=json.loads(argv[argv.index("--mcp-config")+1])["mcpServers"]["slate"]["url"]
 else:
  url=json.loads(re.search(r'url=("http[^"]+")'," ".join(argv)).group(1))
if "Slate preparation only." in prompt:
 if host=="claude":print(json.dumps({"type":"result","session_id":"` + continueThread + `","result":"","is_error":False}))
 sys.exit(0)
if host=="claude":
 print(json.dumps(dict(type="system",subtype="init",session_id=argv[argv.index("--resume")+1] if "--resume" in argv else argv[argv.index("--session-id")+1])),flush=True)
stage=re.search(r'directly in ("[^"]+")',prompt)
if stage: (p/"staging").write_text(json.loads(stage.group(1)))
counter=p/"calls"; n=int(counter.read_text())+1 if counter.exists() else 1; counter.write_text(str(n))
def rpc(method,params=None):
 data=json.dumps({"jsonrpc":"2.0","id":1,"method":method,"params":params or {}}).encode()
 req=urllib.request.Request(url,data,{"Accept":"application/json, text/event-stream","Content-Type":"application/json"})
 return json.load(urllib.request.urlopen(req))["result"]
def project(old):
 keys={"ready":["task_items","replies","delivery_scope","decision_replies","runtime_screenshot_deferral"],"reported":["task_items","replies","delivery_scope","decision_replies","runtime_screenshot_deferral"],"failed":["return_kind","blockers"],"passed":["regression"]}.get(old["outcome"],[])
 return dict({k:old[k] for k in ["summary","solution","evidence","risks","preview","screenshots","tests"]},result={**{k:old[k] for k in keys},"outcome":old["outcome"]})
def submit(receipt):return rpc("tools/call",{"name":"submit_result","arguments":receipt})
tools=rpc("tools/list")["tools"]
assert "submit_result" in [t["name"] for t in tools],tools
schema=next(t["inputSchema"] for t in tools if t["name"]=="submit_result")
assert "result" in schema["properties"]
branches=schema["properties"]["result"]["anyOf"]
outcomes={frozenset(branch["properties"]["outcome"]["enum"]):branch for branch in branches}
if case in ("codex_fallback","codex_tool","claude_dev_tool","dev_unchecked_corrected","dev_unchecked_continue","dev_unchecked_exhausted","dev_after_validation_guard"):
 assert set(outcomes)=={frozenset(("ready","reported")),frozenset(("continue","blocked"))},outcomes
else:
 assert set(outcomes)=={frozenset(("passed",)),frozenset(("failed",)),frozenset(("waiting","blocked")),frozenset(("continue",))},outcomes
 assert "review_wait" in outcomes[frozenset(("waiting","blocked"))]["required"],outcomes
if n>1 and host=="claude":
 if case=="dev_unchecked_continue":
  if n==2:
   assert "--resume" in argv and "FORMAT CORRECTION" in prompt and "--permission-mode" in argv and argv[argv.index("--permission-mode")+1]=="dontAsk",argv
  else:
   assert "--resume" in argv and "CONTINUATION" in prompt and "--dangerously-skip-permissions" in argv,argv
 elif case=="dev_after_validation_guard":
  assert "--resume" in argv and "scheduler guard granted exactly one targeted recovery" in prompt and "--dangerously-skip-permissions" in argv,argv
 else: assert "--resume" in argv and "FORMAT CORRECTION" in prompt and "--permission-mode" in argv and argv[argv.index("--permission-mode")+1]=="dontAsk"
r=dict(version=2,outcome="failed",summary="Observed result",solution="",evidence="Actual assertion failed",risks="",preview="",task_items=None,blockers=[dict(id="R1-01",text="Observed distinct actual defect")],replies=None,return_kind="defect",delivery_scope=None,regression=None,screenshots=None,tests=None,decision_replies=None,runtime_screenshot_deferral=None)
if case in ("tool_repair","invalid_then_json","pi_tool","test_id_collision","stale_error_after_tool"):
 shutil.copy(p/"proof.png",pathlib.Path((p/"staging").read_text())/"proof.png")
 r["screenshots"]=[dict(filename="proof.png",caption="Observed proof")]
 r["preview"]="## Actual preview heading\nHuman description"
 rev=subprocess.check_output(["git","rev-parse","HEAD"],text=True).strip()
 r["tests"]=[dict(id="check1",revision=rev,environment="fixture",command="go-test",scope="suite",start=1,end=2,state="failed",exit="1",intent="normal",evidence="actual")]
passed=dict(r,outcome="passed",blockers=None,return_kind=None,evidence="Independently tested actual behavior",regression=[dict(kind="not_applicable",path="",reason="fixture")])
bad=dict(r,blockers="invalid")
final="ordinary text after a tool result"
if case=="tool_repair":
 for i in range(3):assert submit(bad if i==0 else project(bad))["isError"]
 assert not submit(project(r)).get("isError")
elif case=="test_id_collision":
 rejected=submit(project(r))
 assert rejected["isError"] and "check1" in json.dumps(rejected,ensure_ascii=False),rejected
 r["tests"][0]["id"]="review-check1"
 assert not submit(project(r)).get("isError")
elif case=="invalid_then_json":
 if n==1:
  assert submit(bad)["isError"]
  final=json.dumps(r)
 else: assert not submit(r).get("isError")
elif case=="exhaust":
 shutil.copy(p/"proof.png",pathlib.Path((p/"staging").read_text())/"proof.png")
 bad["screenshots"]=[dict(filename="proof.png",caption="Observed real screenshot")]
 for i in range(4):assert submit(bad)["isError"]
 # host must be stopped after the fourth malformed submission, not loop forever
 time.sleep(60)
 sys.exit(3)
elif case=="mixed_budget":
 for i in range(2):assert submit(bad)["isError"]
 if n>1:time.sleep(60)
 final=json.dumps(r)
elif case=="failed_cannot_pass":
 if n==1:
  assert submit(project(bad))["isError"]
  assert submit(passed)["isError"]
 final=json.dumps(passed)
elif case=="process_fault":
 assert submit(bad)["isError"]
 sys.exit(3)
elif case=="provider_after_tool":
 assert submit(bad)["isError"]
 print(json.dumps(dict(type="result",session_id="` + continueThread + `",result="rate_limit_exceeded",is_error=True)))
 print("rate_limit_exceeded",file=sys.stderr)
 sys.exit(7)
elif case=="stale_error_after_tool":
 if n==1:
  assert submit(bad)["isError"]
  print(json.dumps(dict(type="result",subtype="error_during_execution",session_id=argv[argv.index("--session-id")+1],result="rate_limit_exceeded",is_error=True)))
  print(json.dumps(dict(type="assistant",message=dict(role="assistant",content=[dict(type="text",text="Later normal message")]))))
  sys.exit(0)
 else:assert not submit(project(r)).get("isError")
elif case in ("codex_fallback","codex_tool","claude_dev_tool","dev_unchecked_corrected","dev_unchecked_continue","dev_unchecked_exhausted","dev_after_validation_guard"):
 if host=="codex":
  assert "--output-schema" not in argv and "--output-last-message" not in argv
  if n>1: assert "resume" in argv and "MISSING RECEIPT RECOVERY" in prompt
 if case=="dev_unchecked_continue" and n>1:
  assert pathlib.Path("fixture.txt").read_text()=="implemented"
  if n==3: pathlib.Path("fixture.txt").write_text("implemented and finished next step")
 elif case=="dev_after_validation_guard":
  assert pathlib.Path("fixture.txt").read_text()=="implemented"
 else:
  pathlib.Path("fixture.txt").write_text("implemented")
 scope=dict(kind="full",unverified=None,follow_up_of=None,regression_of=None,verifies=None)
 dev=dict(r,outcome="ready",blockers=None,return_kind=None,evidence="Verified fixture",task_items=[dict(text="Implemented",done=True)],delivery_scope=scope,replies=[dict(id="R1-01",text="Applied fix and verified fresh assertion 42")],decision_replies=[dict(id=int(os.environ["SLATE_TEST_DECISION"]),text="Actual original evidence retained")])
 if case=="dev_after_validation_guard":
  dev["delivery_scope"]=dict(kind="limited",unverified=[dict(item="Independent runtime visual verification",owner="QA")],follow_up_of=None,regression_of=None,verifies=None)
  assert not submit(project(dev)).get("isError")
 elif case=="dev_unchecked_continue":
  if n==1:
   dev["task_items"].append(dict(text="Actual missing implementation",done=False))
   denied=submit(project(dev))
   assert denied["isError"] and "task_items[1].done" in json.dumps(denied,ensure_ascii=False),denied
  elif n==2:
   progress=dict(dev,outcome="continue",summary="Observed progress. Next: implement the missing isolated behavior.",task_items=None,delivery_scope=None,replies=None,decision_replies=None)
   assert not submit(project(progress)).get("isError")
  else:
   dev["task_items"].append(dict(text="Actual missing implementation now completed",done=True))
   assert not submit(project(dev)).get("isError")
 elif case in ("dev_unchecked_corrected","dev_unchecked_exhausted"):
  dev["task_items"].append(dict(text="Independent runtime visual check",done=False))
  dev["delivery_scope"]=dict(kind="limited",unverified=[dict(item="Independent runtime visual verification",owner="QA")],follow_up_of=None,regression_of=None,verifies=None)
  repair=submit(project(dev))
  assert repair["isError"] and "task_items[1].done" in json.dumps(repair,ensure_ascii=False),repair
  assert pathlib.Path("fixture.txt").read_text()=="implemented"
  if case=="dev_unchecked_corrected":
   # This is not a false positive: move the genuinely independent review
   # requirement to its explicit scope instead of marking it done.
   dev["task_items"].pop()
   assert not submit(project(dev)).get("isError")
  else:
   for i in range(3):
    assert submit(project(dev))["isError"]
   time.sleep(60)
   sys.exit(3)
 elif case=="claude_dev_tool":
  shutil.copy(p/"proof.png",pathlib.Path((p/"staging").read_text())/"proof.png")
  dev["screenshots"]=[dict(filename="proof.png",caption="Observed runtime proof")]
  dev["preview"]="## Actual preview heading\nObserved UI"
  assert not submit(project(dev)).get("isError")
 elif case=="codex_tool":assert not submit(project(dev)).get("isError")
 else:final=json.dumps(project(dev))
elif case=="pi_tool": assert not submit(project(r)).get("isError")
if host=="claude":print(json.dumps(dict(type="result",subtype="success",session_id=argv[argv.index("--resume")+1] if "--resume" in argv else argv[argv.index("--session-id")+1],result=final,is_error=False)))
elif host=="codex":
 print(json.dumps(dict(type="thread.started",thread_id="` + continueThread + `")))
 print(json.dumps(dict(type="item.completed",item=dict(type="agent_message",text=final))))
else:print(final)
`
			if err := os.WriteFile(filepath.Join(fixture, tc.host), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			run := dispatchRun{core: core, sessions: t.TempDir(), host: localDispatchHost, structuredReceipts: true, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
				return dispatchReply{}, nil
			}}
			job := dispatchJob{id: card.ID, boardID: board.ID, review: tc.review, engineer: engineer, profile: testDispatchProfile(tc.host), flow: flow, project: board.ProjectPath}
			var block *dispatchBlock
			err := run.handle(t.Context(), job, &block)
			got, e := core.GetCardDetail(t.Context(), card.ID)
			if e != nil {
				t.Fatal(e)
			}
			calls, callErr := os.ReadFile(filepath.Join(fixture, "calls"))
			if callErr != nil {
				t.Fatalf("native child never completed initialization: %v host err=%v note=%q", callErr, err, lastDesktopComment(got))
			}
			if string(calls) != string(rune('0'+tc.calls)) || got.ClaimActive {
				t.Fatalf("calls=%s want=%d active=%v err=%v", calls, tc.calls, got.ClaimActive, err)
			}
			body := lastDesktopComment(got)
			if tc.accepted {
				want := flow.review
				if tc.review {
					want = flow.dev
				}
				if err != nil || got.ColumnID != want || !strings.Contains(body, "Observed result") {
					t.Fatalf("valid receipt not committed: err=%v col=%d body=%s", err, got.ColumnID, body)
				}
				if tc.review && !strings.Contains(body, "- [ ] R1-01 阻塞 Observed distinct actual defect") {
					t.Fatalf("typed blocker not rendered: %s", body)
				}
				if tc.review {
					refs := regexp.MustCompile(`/api/v1/attachments/([0-9a-f]{32})`).FindAllStringSubmatch(body, -1)
					if len(refs) != 1 {
						t.Fatalf("typed screenshot not persisted: %s", body)
					}
					item, data, err := core.GetAttachment(t.Context(), refs[0][1])
					if err != nil || item.BoardID != board.ID || !bytes.Equal(data, syntheticReviewPNG(t)) {
						t.Fatalf("typed screenshot invalid: %v", err)
					}
					report, err := core.CardTestRuns(t.Context(), card.ID)
					wantRuns := 1
					if tc.name == "test_id_collision" {
						wantRuns = 2
					}
					if err != nil || len(report.Runs) != wantRuns || report.Runs[0].State != "failed" {
						t.Fatalf("typed test receipt missing: %+v %v", report, err)
					}
				} else {
					if tc.name == "claude_dev_tool" {
						if !strings.Contains(body, "运行截图") || !strings.Contains(body, "## Actual preview heading") {
							t.Fatalf("typed required UI evidence not rendered: %s", body)
						}
						found := false
						for _, c := range got.Comments {
							if strings.Contains(c.Ext, `"runtime_shots"`) {
								found = true
							}
						}
						if !found {
							t.Fatal("typed screenshot was not accepted as real runtime evidence")
						}
					}
					pending, err := kanban.PendingReworkIDs(got.Comments)
					if err != nil || len(pending) != 0 || len(kanban.DecisionHistory(got.Comments)) != 0 || !strings.Contains(body, "- [x] R1-01 Applied fix") {
						t.Fatalf("typed reply/decision not committed: pending=%v err=%v body=%s", pending, err, body)
					}
				}

			} else {
				want := flow.review
				if !tc.review {
					want = flow.dev
				}
				if err == nil || got.ColumnID != want || body == "" || got.Done {
					t.Fatalf("invalid result was accepted or silent: err=%v col=%d body=%q", err, got.ColumnID, body)
				}
				if tc.name == "dev_unchecked_exhausted" {
					// Failed format corrections are not a new development run.
					// The actual implementation remains in its isolated task checkout.
					worktree := filepath.Join(filepath.Dir(board.ProjectPath), filepath.Base(board.ProjectPath)+"-"+strings.ToLower(got.Key))
					data, e := os.ReadFile(filepath.Join(worktree, "fixture.txt"))
					if e != nil || string(data) != "implemented" {
						t.Fatalf("rejected handoff lost actual development: %q %v", data, e)
					}
					if !strings.Contains(body, "task_items[1].done") {
						t.Fatalf("actionable correction missing: %s", body)
					}
					if got.ReviewLoop == nil || !got.ReviewLoop.GuardPending || got.ReviewLoop.Total != 0 || got.ReviewLoop.Validation == nil || got.ReviewLoop.Validation.Attempts != 4 {
						t.Fatalf("fourth validation not atomically guarded: %+v", got.ReviewLoop)
					}
					reviewer := *board.Engineers[2]
					snap, e := core.BoardSnapshot(t.Context(), board.ID)
					if e != nil {
						t.Fatal(e)
					}
					guardJob, ok := run.pickDispatchJob([]dispatchBoard{{snapshot: snap, flow: flow}}, dispatchWorkRequest{engineer: reviewer, review: true, profile: testDispatchProfile("codex")}, nil, nil)
					if !ok || !guardJob.guard {
						t.Fatal("ordinary review capacity did not select an independent program validation guard")
					}
					run.host = func(ctx context.Context, profile dispatchProfile, dir, prompt string, readOnly bool, session dispatchSession) (dispatchReply, error) {
						if !readOnly || !session.guardReceipt || profile.Host != "claude" || profile.Model != testDispatchProfile("claude").Model || !strings.Contains(prompt, "program-validation") {
							t.Fatalf("wrong guard session/profile: %+v", profile)
						}
						// The guard only receives bounded evidence previews. Explicitly
						// read the source of the current failure before citing it.
						read := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_guard_evidence","arguments":{"comment_id":%d}}}`, got.ReviewLoop.Validation.EvidenceID)
						readReq, e := http.NewRequestWithContext(ctx, http.MethodPost, session.resultURL, strings.NewReader(read))
						if e != nil {
							return dispatchReply{}, e
						}
						readReq.Header.Set("Accept", "application/json, text/event-stream")
						readReq.Header.Set("Content-Type", "application/json")
						readRes, e := http.DefaultClient.Do(readReq)
						if e != nil {
							return dispatchReply{}, e
						}
						var readBody map[string]any
						e = json.NewDecoder(readRes.Body).Decode(&readBody)
						readRes.Body.Close()
						if e != nil || !strings.Contains(fmt.Sprint(readBody), "comment_id") || strings.Contains(fmt.Sprint(readBody), "isError:true") {
							t.Fatalf("guard could not load current evidence: %v %v", readBody, e)
						}
						raw := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_result","arguments":{"action":"continue","reason":"Stage-owned implementation finished; independent visual check remains explicitly deferred","root_cause":"Do not mix review-only checks into a completed development checklist","evidence_ids":[%d],"targets":["program-validation"],"estimated_tokens":1000,"success_probability":90}}}`, got.ReviewLoop.Validation.EvidenceID)
						req, e := http.NewRequestWithContext(ctx, http.MethodPost, session.resultURL, strings.NewReader(raw))
						if e != nil {
							return dispatchReply{}, e
						}
						req.Header.Set("Accept", "application/json, text/event-stream")
						req.Header.Set("Content-Type", "application/json")
						res, e := http.DefaultClient.Do(req)
						if e != nil {
							return dispatchReply{}, e
						}
						defer res.Body.Close()
						var body map[string]any
						if e = json.NewDecoder(res.Body).Decode(&body); e != nil {
							return dispatchReply{}, e
						}
						if _, ok := session.resultTool.Accepted(); !ok {
							t.Fatalf("guard receipt rejected: %v", body)
						}
						return dispatchReply{}, nil
					}
					if err = run.handle(t.Context(), guardJob, nil); err != nil {
						t.Fatal(err)
					}
					t.Setenv("SLATE_TEST_CASE", "dev_after_validation_guard")
					run.host = localDispatchHost
					// Exactly one guard-authorized same-session recovery,
					// retaining its files and no intervening development host.
					if err = run.handle(t.Context(), job, nil); err != nil {
						t.Fatal(err)
					}
					recovered, e := core.GetCardDetail(t.Context(), card.ID)
					realCalls, _ := os.ReadFile(filepath.Join(fixture, "calls"))
					if e != nil || recovered.ColumnID != flow.review || recovered.ClaimActive || string(realCalls) != "2" {
						t.Fatalf("guard-approved recovery failed calls=%s card=%+v err=%v", realCalls, recovered, e)
					}
				}
				if tc.name == "exhaust" {
					checkpoints, err := filepath.Glob(filepath.Join(run.sessions, "*", "*", "review", "claude", "unaccepted-receipt-*"))
					if err != nil || len(checkpoints) != 1 {
						t.Fatalf("expected private unaccepted evidence checkpoint, got %v %v", checkpoints, err)
					}
					if b, err := os.ReadFile(filepath.Join(checkpoints[0], "screenshots", "proof.png")); err != nil || !bytes.Equal(b, syntheticReviewPNG(t)) {
						t.Fatalf("lost real screenshot: %v", err)
					}
					if b, err := os.ReadFile(filepath.Join(checkpoints[0], "UNACCEPTED")); err != nil || len(b) == 0 {
						t.Fatalf("checkpoint not explicitly unaccepted: %v", err)
					}
					if b, err := os.ReadFile(filepath.Join(checkpoints[0], "rejected.json")); err != nil || !strings.Contains(string(b), `"blockers": "invalid"`) {
						t.Fatalf("last rejected tool receipt missing: %v %s", err, b)
					}
					if strings.Contains(body, "unaccepted-receipt-") || strings.Contains(body, "/slate-screenshots-") {
						t.Fatalf("private path exposed on card: %s", body)
					}
				}
				if tc.name == "failed_cannot_pass" && !errors.Is(err, errHostNativeResultMissing) {
					t.Fatalf("native JSON must not bypass failed verdict correction: %v", err)
				}
				if tc.name == "process_fault" && !errors.Is(err, errHostExit) {
					t.Fatalf("real process failure misclassified: %v", err)
				}
				if tc.name == "provider_after_tool" && !errors.Is(err, errProviderBackoff) {
					t.Fatalf("real provider failure misclassified: %v", err)
				}
				if tc.name != "process_fault" && tc.name != "provider_after_tool" && tc.name != "codex_fallback" && tc.name != "failed_cannot_pass" && !strings.Contains(body, "3/3") {
					t.Fatalf("correction exhaustion not visible: %s", body)
				}
			}
		})
	}
}

// Assert the JSON Schema and Go fields actually stay in sync.
func TestStructuredReceiptSchemaShape(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal(structuredReceiptSchema(true), &schema); err != nil {
		t.Fatal(err)
	}
	if len(schema["required"].([]any)) != 2 {
		t.Fatalf("wrong projected schema: %v", schema["required"])
	}
}

func TestCompactMinimalRegressionReceipt(t *testing.T) {
	raw := []byte(`{"summary":"independently executed tests","evidence":"go test passed","result":{"outcome":"passed","regression_paths":["limit_test.go"]}}`)
	reply, err := parseStructuredReceipt(raw, true)
	if err != nil || len(reply.structured.Regression) != 1 || reply.structured.Regression[0].Kind != "auto" {
		t.Fatalf("minimal paths rejected: %+v %v", reply, err)
	}
}

func TestCompactMinimalDevelopmentReceipt(t *testing.T) {
	raw := []byte(`{"summary":"implementation completed","result":{"outcome":"reported","task_items":[{"text":"actual change","done":true}],"delivery_scope":{"kind":"full"}}}`)
	reply, err := parseStructuredReceipt(raw, false)
	if err != nil || reply.DeliveryScope == nil || reply.DeliveryScope.Kind != "full" || reply.DeliveryScope.FollowUpOf != nil {
		t.Fatalf("minimal development rejected or existing links lost: %+v %v", reply, err)
	}
}
