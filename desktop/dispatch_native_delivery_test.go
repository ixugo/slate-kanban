package desktop

import (
	"context"
	"encoding/json"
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

func TestNativeDeliveryRequiresCurrentResponseAndIdentity(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	for _, tc := range []struct {
		name, host, records string
		want                bool
	}{
		{"claude init alone", "claude", `{"type":"system","subtype":"init","session_id":"` + id + `"}`, false},
		{"claude actual assistant", "claude", `{"type":"system","subtype":"init","session_id":"` + id + `"}` + "\n" + `{"type":"assistant","session_id":"` + id + `","message":{"role":"assistant"}}`, true},
		{"claude result genuine", "claude", `{"type":"result","session_id":"` + id + `","result":"done","is_error":false}`, true},
		{"claude wrong id", "claude", `{"type":"assistant","session_id":"11111111-2222-4333-8444-666666666666","message":{"role":"assistant"}}`, false},
		{"codex start alone", "codex", `{"type":"thread.started","thread_id":"` + id + `"}` + "\n" + `{"type":"turn.started"}`, false},
		{"codex actual item", "codex", `{"type":"thread.started","thread_id":"` + id + `"}` + "\n" + `{"type":"item.completed","item":{"type":"agent_message"}}`, true},
		{"codex wrong id", "codex", `{"type":"thread.started","thread_id":"11111111-2222-4333-8444-666666666666"}` + "\n" + `{"type":"turn.completed"}`, false},
		{"codex no identity", "codex", `{"type":"turn.completed"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := dispatchNativeDelivery{host: tc.host, expected: id}
			o.Write([]byte(tc.records))
			got := o.confirmed()
			if (got == id) != tc.want {
				t.Fatalf("observed %q want confirmed=%t", got, tc.want)
			}
		})
	}
}

func TestPiNativeDeliveryRequiresOneExactAppend(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	for _, host := range []string{"pi", "on-my-pi"} {
		t.Run(host, func(t *testing.T) {
			dir := t.TempDir()
			conv := filepath.Join(dir, "conversations")
			if err := os.Mkdir(conv, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(conv, "session.jsonl")
			header := `{"type":"session","id":"` + id + `"}` + "\n"
			if err := os.WriteFile(path, []byte(header), 0600); err != nil {
				t.Fatal(err)
			}
			cursor, ok := beginPiDelivery(dir)
			if !ok {
				t.Fatal("valid identity missing")
			}
			promptFile := filepath.Join(dir, "instructions.md")
			prompt := "only new context"
			text := "<file name=" + string(mustJSON(promptFile)) + ">\n" + prompt + "\n</file>\nFollow the attached task instructions."
			row := func(role, body string) []byte {
				raw, _ := json.Marshal(map[string]any{"type": "message", "message": map[string]any{"role": role, "content": []map[string]string{{"type": "text", "text": body}}}})
				return append(raw, '\n')
			}
			appendRow := func(b []byte) {
				f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
				if e != nil {
					t.Fatal(e)
				}
				defer f.Close()
				if _, e = f.Write(b); e != nil {
					t.Fatal(e)
				}
			}
			appendRow(row("user", text))
			if got := cursor.complete(dir, promptFile, prompt); got != "" {
				t.Fatal("unanswered prompt established delivery")
			}
			appendRow(row("assistant", "actual result"))
			if got := cursor.complete(dir, promptFile, prompt); got != id {
				t.Fatalf("actual append lost: %q", got)
			}
			after, ok := beginPiDelivery(dir)
			if !ok {
				t.Fatal("new cursor missing")
			}
			boundary := after.boundaryDigest(after.offset)
			if boundary == "" {
				t.Fatal("missing sent-boundary hash")
			}
			appendRow(row("assistant", "new later append"))
			next, ok := singlePiConversation(dir)
			if !ok || next.boundaryDigest(after.offset) != boundary {
				t.Fatal("unchanged prior append was not recognized")
			}
			if got := after.complete(dir, promptFile, prompt); got != "" {
				t.Fatal("old history replayed as new delivery")
			}
			if got := cursor.complete(dir, promptFile, "different text"); got != "" {
				t.Fatal("wrong input accepted")
			}
			if err := os.WriteFile(path, []byte(header), 0600); err != nil {
				t.Fatal(err)
			}
			truncated, ok := singlePiConversation(dir)
			if !ok || truncated.boundaryDigest(after.offset) != "" {
				t.Fatal("truncated session preserved fictitious watermark")
			}
			if err := os.WriteFile(filepath.Join(conv, "second.jsonl"), []byte(header), 0600); err != nil {
				t.Fatal(err)
			}
			if got := cursor.complete(dir, promptFile, prompt); got != "" {
				t.Fatal("ambiguous resume accepted")
			}
			s := dispatchSession{dir: dir, structuredReceipt: true}
			if _, err := s.piArgs(host); !errors.Is(err, errHostNoSession) {
				t.Fatal("multiple native session files must not be resumed", err)
			}
		})
	}
}

func TestCompactedNativeStaleRunKeepsSentCursorAndOnlyNewFeedback(t *testing.T) {
	for _, host := range []string{"claude", "codex"} {
		for _, staleReceipt := range []bool{false, true} {
			name := host + "/natural_exit"
			if staleReceipt {
				name = host + "/old_receipt_rejected"
			}
			t.Run(name, func(t *testing.T) { testCompactedNativeStaleRun(t, host, staleReceipt) })
		}
	}
}
func testCompactedNativeStaleRun(t *testing.T, host string, staleReceipt bool) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("fixture requires Python")
	}
	core, human, board, flow := newDispatchTestBoard(t)
	const previous = "UNIQUE_OLD_REQUIREMENT_NOT_REPLAYED"
	const newFeedback = "UNIQUE_NEW_FEEDBACK_N_PLUS_1"
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Read-only report", Description: previous + strings.Repeat(" old requirement", 1200), ColumnID: flow.dev})
	fixture := t.TempDir()
	t.Setenv("PATH", fixture+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DELIVERY_FIXTURE", fixture)
	t.Setenv("DELIVERY_HOST", host)
	if staleReceipt {
		t.Setenv("DELIVERY_SUBMIT_STALE", "1")
	} else {
		t.Setenv("DELIVERY_SUBMIT_STALE", "")
	}
	const script = `#!/usr/bin/env python3
import os,sys,pathlib,json,time,urllib.request,urllib.error
p=pathlib.Path(os.environ["DELIVERY_FIXTURE"]);args=sys.argv[1:];prompt=sys.stdin.read()
if "Slate preparation only." in prompt:sys.exit(0)
host=os.environ["DELIVERY_HOST"]
if host=="claude":
 session=args[args.index("--session-id")+1] if "--session-id" in args else args[args.index("--resume")+1]
 url=json.loads(args[args.index("--mcp-config")+1])["mcpServers"]["slate"]["url"]
else:
 session="11111111-2222-4333-8444-555555555555"
 cfg=next(a for a in args if a.startswith("mcp_servers="))
 url=json.loads(cfg.split("url=",1)[1].split(",enabled_tools=",1)[0])
first=not (p/"calls").exists()
with (p/"calls").open("a") as f:f.write(session+"\n")
(p/("first-prompt" if first else "second-prompt")).write_text(prompt)
if first:(p/"old-url").write_text(url)
else:
 assert "DEVELOPMENT FEEDBACK RECHECK 1/1" in prompt
 assert url!=(p/"old-url").read_text()
 try:
  urllib.request.urlopen(urllib.request.Request((p/"old-url").read_text(),b'{}'),timeout=1)
  raise AssertionError("old endpoint still available")
 except urllib.error.URLError:pass
 (p/"second-ready").write_text("yes")
 deadline=time.monotonic()+10
 while not (p/"second-go").exists():
  assert time.monotonic()<deadline
  time.sleep(.02)
if host=="claude":
 print(json.dumps(dict(type="system",subtype="init",session_id=session)),flush=True)
 print(json.dumps(dict(type="assistant",session_id=session,message=dict(role="assistant"))),flush=True)
 print(json.dumps(dict(type="system",subtype="compact_boundary",session_id=session)),flush=True)
else:
 print(json.dumps(dict(type="thread.started",thread_id=session)),flush=True)
 print(json.dumps(dict(type="item.completed",item=dict(type="agent_message",text="actual response"))),flush=True)
 print(json.dumps(dict(type="item.completed",item=dict(type="context_compaction"))),flush=True)
if first:
 (p/"ready").write_text("yes")
 deadline=time.monotonic()+10
 while not (p/"go").exists():
  assert time.monotonic()<deadline
  time.sleep(.02)
 req=urllib.request.Request(url,json.dumps(dict(jsonrpc="2.0",id=1,method="tools/call",params=dict(name="get_task_context",arguments=dict(reason="feedback changed")))).encode(),{"Content-Type":"application/json","Accept":"application/json, text/event-stream"})
 data=json.load(urllib.request.urlopen(req,timeout=8))["result"]
 assert not data.get("isError") and "UNIQUE_NEW_FEEDBACK_N_PLUS_1" in json.dumps(data),data
 if os.environ.get("DELIVERY_SUBMIT_STALE"):
  receipt=dict(summary="stale old report",result=dict(outcome="reported",task_items=[dict(text="reported",done=True)],delivery_scope=dict(kind="full")))
  req=urllib.request.Request(url,json.dumps(dict(jsonrpc="2.0",id=1,method="tools/call",params=dict(name="submit_result",arguments=receipt))).encode(),{"Content-Type":"application/json","Accept":"application/json, text/event-stream"})
  data=json.load(urllib.request.urlopen(req,timeout=8))["result"]
  assert data.get("isError") or not data.get("structuredContent",{}).get("accepted"),data
else:
 assert ("--resume" in args if host=="claude" else "resume" in args and session in args) and "UNIQUE_NEW_FEEDBACK_N_PLUS_1" in prompt and "UNIQUE_OLD_REQUIREMENT_NOT_REPLAYED" not in prompt,prompt
 receipt=dict(summary="actual report",result=dict(outcome="reported",task_items=[dict(text="reported",done=True)],delivery_scope=dict(kind="full"),feedback_ack_ids=[int((p/"added-id").read_text())]))
 req=urllib.request.Request(url,json.dumps(dict(jsonrpc="2.0",id=1,method="tools/call",params=dict(name="submit_result",arguments=receipt))).encode(),{"Content-Type":"application/json","Accept":"application/json, text/event-stream"})
 data=json.load(urllib.request.urlopen(req,timeout=8))["result"]
 assert data["structuredContent"]["accepted"],data
if host=="claude":print(json.dumps(dict(type="result",subtype="success",session_id=session,result="native fixture done",is_error=False)),flush=True)
else:print(json.dumps(dict(type="turn.completed")),flush=True)
`
	if err := os.WriteFile(filepath.Join(fixture, host), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	d := dispatchRun{core: core, host: localDispatchHost, structuredReceipts: true, sessions: t.TempDir(), prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		return dispatchReply{}, nil
	}}
	job := dispatchJob{id: card.ID, boardID: board.ID, engineer: *board.Engineers[0], profile: testDispatchProfile(host), flow: flow, project: board.ProjectPath}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	var block *dispatchBlock
	go func() { done <- d.handle(ctx, job, &block) }()
	waitDesktopCheck(t, func() bool { _, e := os.Stat(filepath.Join(fixture, "ready")); return e == nil })
	added, err := core.AddComment(ctx, human, card.ID, newFeedback)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(fixture, "added-id"), []byte(strconv.FormatInt(added.Comment.ID, 10)), 0600); err != nil {
		t.Fatal(err)
	}
	firstVersion := mustCard(t, core, card.ID).Version
	if err = os.WriteFile(filepath.Join(fixture, "go"), []byte("yes"), 0600); err != nil {
		t.Fatal(err)
	}
	waitDesktopCheck(t, func() bool { _, e := os.Stat(filepath.Join(fixture, "second-ready")); return e == nil })
	current := mustCard(t, core, card.ID)
	if !current.ClaimActive || current.Version != firstVersion || current.ColumnID != flow.dev || current.PendingAcceptance {
		t.Fatal("old stale receipt crossed delivery gate or lease replaced")
	}
	session, err := taskDispatchSession(d.sessions, job, current.Key)
	if err != nil {
		t.Fatal(err)
	}
	anchor, err := session.readPromptAnchor()
	if err != nil || anchor.Native == "" || !anchor.Compacted {
		t.Fatalf("actual sent compacted context was not retained: %+v %v", anchor, err)
	}
	if _, seen := anchor.Comments[added.Comment.ID]; seen {
		t.Fatal("N+1 feedback marked confirmed before native response")
	}
	if err = os.WriteFile(filepath.Join(fixture, "second-go"), []byte("yes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatalf("native same-ID delta failed: %v", err)
	}
	current = mustCard(t, core, card.ID)
	if current.ClaimActive || current.ColumnID != flow.review || current.PendingAcceptance {
		t.Fatal("new exact report did not enter review")
	}
	raw, _ := os.ReadFile(filepath.Join(fixture, "calls"))
	ids := strings.Fields(string(raw))
	first, _ := os.ReadFile(filepath.Join(fixture, "first-prompt"))
	second, _ := os.ReadFile(filepath.Join(fixture, "second-prompt"))
	if len(ids) != 2 || ids[0] != ids[1] || len(second) >= len(first) || strings.Contains(string(second), previous) || strings.Count(string(second), newFeedback) != 1 {
		t.Fatalf("unexpected delivery delta: native calls=%v first=%d second=%d", ids, len(first), len(second))
	}
	updated, err := session.readPromptAnchor()
	if err != nil {
		t.Fatal(err)
	}
	if _, seen := updated.Comments[added.Comment.ID]; !seen {
		t.Fatal("confirmed new feedback was not advanced")
	}
	t.Logf("same native compacted stale input: %d -> %d bytes", len(first), len(second))
}
