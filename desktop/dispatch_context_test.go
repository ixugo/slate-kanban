package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func createContextCard(t *testing.T, core kanban.Core, actor kanban.Actor, boardID int64, in kanban.CreateCardInput) *kanban.Card {
	t.Helper()
	card, err := core.CreateCard(t.Context(), actor, boardID, in)
	if err != nil {
		t.Fatal(err)
	}
	return card
}

func TestPreparationCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	for _, tc := range []struct {
		name                string
		deps, tags, blocked bool
	}{
		{"complete", true, true, false}, {"tags", true, false, false}, {"deps", false, true, false}, {"both", false, false, false}, {"blocked", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, human, board, flow := newDispatchTestBoard(t)
			col := flow.done
			if tc.blocked {
				col = flow.todo
			}
			old := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "历史", Description: "关键字%_", ColumnID: col})
			createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "关键字12", Tags: []string{"新增"}, ColumnID: flow.done})
			if tc.name == "both" {
				for i := range 51 {
					createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: fmt.Sprintf("关键字%%_候选%d", i), ColumnID: flow.done})
				}
			}
			in := kanban.CreateCardInput{Title: "当前任务", Description: "关键字%_", ColumnID: flow.todo}
			if tc.deps {
				in.WaitsOn = []int64{old.ID}
			}
			if tc.tags {
				in.Tags = []string{"已有"}
			}
			card := createContextCard(t, core, human, board.ID, in)
			job := dispatchJob{peers: chatSnapshot(t, core, board.ID), id: card.ID, engineer: *board.Engineers[0], profile: dispatchProfile{Host: "claude", Model: "fixture-model"}, flow: flow, project: board.ProjectPath}
			bin := t.TempDir()
			t.Setenv("HOME", bin)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			script := fmt.Sprintf(`#!/usr/bin/env python3
import json,sys,urllib.request,os
args=sys.argv
url=json.loads(args[args.index("--mcp-config")+1])["mcpServers"]["slate"]["url"]
def tool(name,**params):
 data=json.dumps(dict(jsonrpc="2.0",id=1,method="tools/call",params=dict(name=name,arguments=params))).encode()
 req=urllib.request.Request(url,data,{"Accept":"application/json, text/event-stream","Content-Type":"application/json"})
 return json.load(urllib.request.urlopen(req))
list_req=urllib.request.Request(url,json.dumps(dict(jsonrpc="2.0",id=2,method="tools/list",params={})).encode(),{"Accept":"application/json, text/event-stream","Content-Type":"application/json"})
listed=json.load(urllib.request.urlopen(list_req))
actual={t["name"] for t in listed["result"]["tools"]}
expected={"update_card"}
if "search_cards" in str(args): expected.add("search_cards")
assert actual==expected,listed
assert "--restricted" in args and "--disable-slash-commands" in args and args[args.index("--tools")+1]=="",args
patch={}
if %d==0:
 hits=tool("search_cards",keywords=["关键字%%_"])
 assert "历史" in str(hits) and "关键字12" not in str(hits),hits
 assert tool("update_card",waits_on=[%d])["result"]["isError"]
 patch["waits_on"]=[%d,%d]
else:
 assert "search_cards" not in str(args)
if %d==0:patch["tags"]=["新增"]
assert not tool("update_card",**patch)["result"].get("isError")
open(os.path.join(os.environ["HOME"],"calls"),"a").write("1")
`, len(in.WaitsOn), card.ID, old.ID, old.ID, len(in.Tags))
			if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			phases := 0
			run := dispatchRun{core: core, prepareHost: localDispatchHost, sessions: t.TempDir(), host: func(_ context.Context, p dispatchProfile, dir, prompt string, ro bool, s dispatchSession) (dispatchReply, error) {
				phases++
				if ro || strings.Contains(prompt, "Slate advisory planning") || p.Effort != "medium" || !strings.Contains(prompt, old.Key) || (!tc.tags && !strings.Contains(prompt, "新增")) {
					t.Fatal(p, prompt)
				}
				return dispatchReply{}, errHostConnectivity
			}}
			err := run.handle(t.Context(), job, nil)
			got := mustCard(t, core, card.ID)
			calls, _ := os.ReadFile(filepath.Join(bin, "calls"))
			if (tc.deps && tc.tags && len(calls) != 0) || (!(tc.deps && tc.tags) && string(calls) != "1") || len(got.WaitsOn) != 1 || got.WaitsOn[0] != old.ID || len(got.Tags) != 1 || tc.tags && got.Tags[0] != "已有" {
				t.Fatalf("calls=%s deps=%v tags=%v err=%v", calls, got.WaitsOn, got.Tags, err)
			}
			if tc.blocked {
				if phases != 0 || got.ColumnID != flow.todo || got.ClaimActive || !errors.Is(err, errDispatchSuperseded) {
					t.Fatal(phases, got.Card, err)
				}
			} else if phases != 1 || !errors.Is(err, errHostConnectivity) {
				t.Fatal(phases, got.Card, err)
			}
		})
	}
}

func TestDependencyHistoryUsesSameSafeCompaction(t *testing.T) {
	long := strings.Repeat("old repeated implementation log; ", 1000)
	older := promptHistoryRow(1, "agent", long, `{"report_kind":"development_handoff"}`, 0)
	newer := promptHistoryRow(2, "agent", "Current verified evidence", `{"report_kind":"development_handoff"}`, 0)
	user := promptHistoryRow(3, "human", "Keep actual behavior", "", 0)
	dep := &kanban.CardDetail{
		CardView: &kanban.CardView{Card: &kanban.Card{ID: 2, BoardID: 1, Title: "fixture", Description: "dependency scope"}},
		Comments: []*kanban.Comment{older, newer, user},
	}
	before := historyCardOf(dep.CardView, dep.Comments)
	got := dependencyHistoryCard(dep)
	if len(got.Comments) != 3 || strings.Contains(got.Comments[0].Body, long) || !strings.Contains(got.Comments[0].Body, "comment ID 1") {
		t.Fatalf("historical dependency not compacted: comments=%d first=%d chars", len(got.Comments), len(got.Comments[0].Body))
	}
	t.Logf("historical dependency body: %d -> %d bytes", len(before.Comments[0].Body), len(got.Comments[0].Body))
	if got.Comments[1].Body != newer.Body || got.Comments[2].Body != user.Body || older.Body != long {
		t.Fatal("lost current evidence, user instruction, or mutated source")
	}
}
