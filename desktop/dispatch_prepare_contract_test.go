package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// A real native CLI-shaped child process exercises the actual short-lived
// preparation MCP HTTP server, session reuse and optional handoff behavior.
func TestPreparationFormatCorrectionsCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	for _, tc := range []struct {
		name       string
		calls      int
		deps, tags bool
	}{
		{"shape_then_success", 2, true, true},
		{"no_match", 1, false, false},
		{"no_op_after_error", 2, false, false},
		{"exhaust", 4, false, false},
		{"partial_then_success", 3, true, true},
		{"business_error", 1, false, false},
		{"no_session", 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, human, board, flow := newDispatchTestBoard(t)
			card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "target", Description: "unique-keyword", ColumnID: flow.todo})
			in := kanban.CreateCardInput{Title: "unique-keyword candidate", ColumnID: flow.done, Tags: []string{"valid-tag"}}
			if tc.name == "business_error" {
				in.WaitsOn = []int64{card.ID}
			}
			old := createContextCard(t, core, human, board.ID, in)
			job := dispatchJob{peers: chatSnapshot(t, core, board.ID), id: card.ID, engineer: *board.Engineers[0], profile: dispatchProfile{Host: "claude", Model: "fixture-model"}, flow: flow, project: board.ProjectPath}
			bin := t.TempDir()
			t.Setenv("HOME", bin)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			script := fmt.Sprintf(`#!/usr/bin/env python3
import json,sys,urllib.request,os
args=sys.argv
url=json.loads(args[args.index("--mcp-config")+1])["mcpServers"]["slate"]["url"]
prompt=sys.stdin.read()
path=os.path.join(os.environ["HOME"],"prep-calls")
previous=json.load(open(path)) if os.path.exists(path) else []
attempt=len(previous)+1
sid=args[args.index("--resume")+1] if "--resume" in args else args[args.index("--session-id")+1]
if previous:
 assert "--resume" in args and sid==previous[0]["sid"] and url==previous[0]["url"], args
 assert "PREPARATION FORMAT CORRECTION" in prompt and f"{attempt-1}/3" in prompt,prompt
previous.append(dict(sid=sid,url=url,prompt=prompt))
json.dump(previous,open(path,"w"))
def call(name,**params):
 data=json.dumps(dict(jsonrpc="2.0",id=1,method="tools/call",params=dict(name=name,arguments=params))).encode()
 request=urllib.request.Request(url,data,{"Accept":"application/json, text/event-stream","Content-Type":"application/json"})
 return json.load(urllib.request.urlopen(request))
def rejected(reply): return reply.get("result",{}).get("isError") or reply.get("error")
def ok(reply): assert not rejected(reply),reply
case=%q
candidate=%d
if case=="shape_then_success":
 if attempt==1:
  reply=call("search_cards",keywords="bad scalar")
  assert rejected(reply) and "keywords must be a JSON array of strings" in str(reply),reply
 else:
  assert "keywords must be a JSON array of strings" in prompt,prompt
  ok(call("search_cards",keywords=["unique-keyword"]))
  ok(call("update_card",waits_on=[candidate],tags=["valid-tag"]))
elif case=="no_match":
 # No tool action is a valid optional result.
 pass
elif case=="no_op_after_error":
 if attempt==1:
  assert rejected(call("update_card",tags=42))
 else:
  ok(call("update_card"))
elif case=="exhaust":
 assert rejected(call("search_cards",keywords=[]))
 if attempt>1: assert "1–8 literal nonempty strings" in prompt,prompt
elif case=="partial_then_success":
 if attempt==1:
  ok(call("update_card",tags=["valid-tag"]))
  assert rejected(call("update_card",waits_on=[candidate]))
 elif attempt==2:
  ok(call("search_cards",keywords=["unique-keyword"]))
  reply=call("update_card",tags=["valid-tag"],waits_on=[candidate])
  assert rejected(reply) and "already populated" in str(reply),reply
 else:
  assert "already populated" in prompt,prompt
  ok(call("update_card",waits_on=[candidate]))
elif case=="business_error":
 ok(call("search_cards",keywords=["unique-keyword"]))
 # Candidate is in the same board/search result but depends on target;
 # the core rejects the real cycle. It is NOT a format error.
 assert rejected(call("update_card",waits_on=[candidate]))
elif case=="no_session":
 assert rejected(call("search_cards",keywords=[]))
 sys.exit(0)
print(json.dumps(dict(type="result",session_id=sid,result="",is_error=False)))
`, tc.name, old.ID)
			if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			formal := 0
			run := dispatchRun{core: core, prepareHost: localDispatchHost, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, _, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
				if readOnly {
					t.Fatal("unexpected planning phase")
				}
				formal++
				return dispatchReply{Outcome: outcomeReported, Summary: "Actual formal work completed.\nSlate scope: {\"kind\":\"prototype\"}", Items: "- [x] formal task"}, nil
			}}
			if err := run.handle(t.Context(), job, nil); err != nil {
				t.Fatal(err)
			}
			got := mustCard(t, core, card.ID)
			raw, err := os.ReadFile(filepath.Join(bin, "prep-calls"))
			if err != nil {
				t.Fatal(err)
			}
			var attempts []map[string]string
			if err = json.Unmarshal(raw, &attempts); err != nil {
				t.Fatal(err)
			}
			if len(attempts) != tc.calls || formal != 1 || got.ColumnID != flow.review {
				t.Fatalf("prepare calls=%d formal=%d column=%d", len(attempts), formal, got.ColumnID)
			}
			if tc.deps != (len(got.WaitsOn) == 1 && got.WaitsOn[0] == old.ID) || tc.tags != (len(got.Tags) == 1 && got.Tags[0] == "valid-tag") {
				t.Fatalf("deps=%v tags=%v", got.WaitsOn, got.Tags)
			}
			visible := 0
			for _, comment := range got.Comments {
				if comment.Body != "" {
					visible++
					if !strings.Contains(comment.Body, "Actual formal work") {
						t.Fatalf("optional preparation leaked a comment: %s", comment.Body)
					}
				}
			}
			if visible != 1 {
				t.Fatalf("visible comments=%d", visible)
			}
		})
	}
}

func TestPreparationArgumentProblem(t *testing.T) {
	for _, tc := range []struct {
		tool, args string
		bad        bool
	}{
		{"search_cards", `{"keywords":["one"]}`, false},
		{"search_cards", `{"keywords":3}`, true},
		{"search_cards", `{"keywords":null}`, true},
		{"search_cards", `{"words":["one"]}`, true},
		{"search_cards", `{"keywords":["a"],"keywords":["b"]}`, true},
		{"update_card", `{"waits_on":[1.5]}`, true},
		{"update_card", `{"waits_on":["1"]}`, true},
		{"update_card", `{"tags":["one"],"extra":true}`, true},
		{"update_card", `{}`, false},
		{"unknown", `{}`, true},
	} {
		if got := preparationArgumentProblem(tc.tool, json.RawMessage(tc.args)); (got != "") != tc.bad {
			t.Errorf("%s %s: %q", tc.tool, tc.args, got)
		}
	}
}
