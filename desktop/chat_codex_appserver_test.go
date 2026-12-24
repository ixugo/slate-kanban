package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCodexAppServerProtocolFixture(t *testing.T) {
	scenario := os.Getenv("SLATE_APP_SERVER_FIXTURE")
	if scenario == "" {
		t.Skip("fixture subprocess only")
	}
	d := json.NewDecoder(os.Stdin)
	e := json.NewEncoder(os.Stdout)
	read := func(method string) map[string]any {
		t.Helper()
		var v map[string]any
		if err := d.Decode(&v); err != nil || v["method"] != method {
			t.Fatalf("expected %s: %+v %v", method, v, err)
		}
		return v
	}
	response := func(req map[string]any, result any) {
		if err := e.Encode(map[string]any{"id": req["id"], "result": result}); err != nil {
			t.Fatal(err)
		}
	}
	response(read("initialize"), map[string]any{})
	read("initialized")
	req := read("thread/start")
	p := mapValue(req, "params")
	if p["sandbox"] != "read-only" || p["approvalPolicy"] != "never" || p["threadSource"] != "user" || p["ephemeral"] != false || p["model"] != "fixture-model" {
		t.Fatalf("permissions: %+v", p)
	}
	sandbox := "readOnly"
	if scenario == "bad-policy" {
		sandbox = "dangerFullAccess"
	}
	id := chatFixtureNativeID
	response(req, map[string]any{"thread": map[string]any{"id": id}, "cwd": p["cwd"], "sandbox": map[string]any{"type": sandbox, "networkAccess": false}, "approvalPolicy": "never"})
	if scenario == "bad-policy" {
		var v map[string]any
		if d.Decode(&v) != io.EOF {
			t.Fatal("unsafe policy proceeded to turn")
		}
		return
	}
	req = read("turn/start")
	p = mapValue(req, "params")
	parts := listValue(p, "input")
	if p["threadId"] != id || p["model"] != "fixture-model" || p["effort"] != "high" || len(parts) != 2 || mapValue(map[string]any{"part": parts[1]}, "part")["type"] != "localImage" {
		t.Fatalf("turn: %+v", p)
	}
	response(req, map[string]any{"turn": map[string]any{"id": "owned"}})
	notify := func(method string, params map[string]any) {
		if err := e.Encode(map[string]any{"method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
	}
	completed := func(thread, turn, status string) {
		notify("turn/completed", map[string]any{"threadId": thread, "turn": map[string]any{"id": turn, "status": status}})
	}
	if scenario == "cancel" {
		req = read("turn/interrupt")
		params := mapValue(req, "params")
		if params["turnId"] != "owned" || params["threadId"] != id {
			t.Fatal("interrupted wrong turn")
		}
		response(req, map[string]any{})
		completed(id, "owned", "interrupted")
		return
	}
	if scenario == "disconnect" {
		return
	}
	// Unrelated completion must not close the owned turn.
	completed(id, "foreign", "completed")
	completed("unrelated", "owned", "completed")
	// A server initiated approval is denied, never submitted as a user approval.
	_ = e.Encode(map[string]any{"id": "request", "method": "item/commandExecution/requestApproval", "params": map[string]any{}})
	var denial map[string]any
	if err := d.Decode(&denial); err != nil || denial["id"] != "request" || denial["error"] == nil {
		t.Fatalf("unexpected approval granted: %+v: %v", denial, err)
	}
	item := func(method string, item map[string]any) {
		notify(method, map[string]any{"threadId": id, "turnId": "owned", "item": item})
	}
	item("item/started", map[string]any{"type": "commandExecution", "id": "cmd", "command": "read fixture"})
	item("item/completed", map[string]any{"type": "commandExecution", "id": "cmd", "aggregatedOutput": "fixture output", "exitCode": 0})
	item("item/started", map[string]any{"type": "agentMessage", "id": "msg", "phase": "final_answer"})
	notify("item/agentMessage/delta", map[string]any{"threadId": id, "turnId": "owned", "itemId": "msg", "delta": "Hello"})
	notify("item/agentMessage/delta", map[string]any{"threadId": id, "turnId": "owned", "itemId": "msg", "delta": " world"})
	item("item/completed", map[string]any{"type": "agentMessage", "id": "msg", "phase": "final_answer", "text": "Hello world"})
	notify("thread/tokenUsage/updated", map[string]any{"threadId": id, "turnId": "owned", "tokenUsage": map[string]any{"last": map[string]any{"totalTokens": 1234}, "total": map[string]any{"totalTokens": 999999}}})
	if scenario == "failed" {
		completed(id, "owned", "failed")
		return
	}
	completed(id, "owned", "completed")
}

func TestCodexAppServerProtocol(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"completed", "bad-policy", "failed", "disconnect", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "codex")
			if err := os.WriteFile(path, []byte("#!/bin/sh\nexec "+strconv.Quote(exe)+" -test.run='^TestCodexAppServerProtocolFixture$' -- \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SLATE_APP_SERVER_FIXTURE", scenario)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			input := chatTurn{Profile: dispatchProfile{Host: "codex", Model: "fixture-model", Effort: "high"}, Prompt: "Fixture question"}
			var output bytes.Buffer
			var stderr bytes.Buffer
			var text strings.Builder
			var activity []chatMessage
			live := chatStream{emit: func(s string) { text.WriteString(s) }, activity: func(m chatMessage) { activity = append(activity, m) }}
			out := io.MultiWriter(&output, &live)
			if scenario == "cancel" {
				// A real fixture has accepted turn/start by this time, then waits only
				// for the scoped protocol interrupt. No fake completion can be applied.
				timer := time.AfterFunc(500*time.Millisecond, cancel)
				defer timer.Stop()
			}
			err := runCodexChat(ctx, path, root, codexChatArgs(root, ""), nil, input, []chatAttachment{{path: filepath.Join(root, "fixture.png"), picture: true}}, out, &stderr)
			if scenario != "completed" {
				if err == nil {
					t.Fatal("unexpected successful turn")
				}
				if scenario == "cancel" && ctx.Err() == nil {
					t.Fatalf("cancel fixture never reached cancellation: %v %s", err, stderr.String())
				}
				return
			}
			if err != nil {
				t.Fatalf("%v %s %s", err, stderr.String(), output.String())
			}
			id, reply := chatReply("codex", output.Bytes())
			usage := chatReplyUsage("codex", output.Bytes())
			if id != chatFixtureNativeID || reply != "Hello world" || text.String() != reply || usage == nil || usage.Used != 1234 || len(activity) != 2 || activity[1].Exit == nil || *activity[1].Exit != 0 {
				t.Fatalf("id=%s reply=%s delta=%s usage=%+v activity=%+v", id, reply, text.String(), usage, activity)
			}
		})
	}
}
