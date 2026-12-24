package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

func TestChatTaskMCPStageStrict(t *testing.T) {
	core, _, board, _ := newDispatchTestBoard(t)
	initial := chatSnapshot(t, core, board.ID)
	valid := `{"tasks":[{"turn":"nonce","title":"Fixture","description":"plan","acceptance":["test"],"risk":"low","evidence_type":"backend","after":[],"existing_keys":[]}]}`
	for _, raw := range []string{
		`{"tasks":null}`, `{"tasks":[],"tasks":[]}`, `{"tasks":[],"extra":1}`, `{"tasks":[{"turn":"nonce","title":"Fixture","description":"plan","acceptance":[],"risk":"low","evidence_type":"backend","after":[],"existing_keys":[]}]}`,
		`{"tasks":[{"turn":"old","title":"Fixture","description":"plan","acceptance":["test"],"risk":"low","evidence_type":"backend","after":[],"existing_keys":[]}]}`,
		`{"tasks":[{"turn":"nonce","action":"move","key":"OTHER-1","column":"Todo"}]}`,
	} {
		stage, err := newChatTaskStage(initial, "nonce", "source")
		if err != nil {
			t.Fatal(err)
		}
		if err := stage.stageAttempt(0, []byte(raw)); err == nil {
			t.Fatalf("accepted invalid batch: %s", raw)
		}
		if err := stage.stageAttempt(0, []byte(valid)); err != nil {
			t.Fatal(err)
		}
		if tasks, problem, _ := stage.finish(); problem != "" || len(tasks) != 1 {
			t.Fatalf("valid staged task not accepted: %q", problem)
		}
	}
	fresh, _ := core.BoardSnapshot(t.Context(), board.ID)
	if len(fresh.Cards) != 0 {
		t.Fatal("staging mutated the board")
	}
}

func TestChatTaskMCPRejectsExpiredAttempt(t *testing.T) {
	core, _, board, _ := newDispatchTestBoard(t)
	stage, err := newChatTaskStage(chatSnapshot(t, core, board.ID), "nonce", "source")
	if err != nil {
		t.Fatal(err)
	}
	stage.begin()
	old := stage.epoch
	stage.begin()
	if err := stage.stageAttempt(old, []byte(`{"tasks":[]}`)); err == nil {
		t.Fatal("expired attempt accepted")
	}
	if err := stage.stageAttempt(stage.epoch, []byte(`{"tasks":[]}`)); err != nil {
		t.Fatal(err)
	}
	if _, problem, _ := stage.finish(); problem != "" {
		t.Fatal(problem)
	}
	if err := stage.stageAttempt(stage.epoch, []byte(`{"tasks":[]}`)); err == nil {
		t.Fatal("completed attempt accepted a new submission")
	}
}

func TestChatTaskHostCommandsLimitTools(t *testing.T) {
	const url = "http://127.0.0.1:18001/test"
	for _, host := range []string{"codex", "claude", "pi", "on-my-pi"} {
		ordinary, err := chatCommand(testDispatchProfile(host), nil, "/project", "/tmp/pi", "/tmp/prompt.md")
		if err != nil {
			t.Fatal(err)
		}
		args, err := chatCommandWithTask(testDispatchProfile(host), nil, "/project", "/tmp/pi", "/tmp/prompt.md", url, "/tmp/isolated.ts")
		if err != nil {
			t.Fatal(err)
		}
		a, b := strings.Join(args, " "), strings.Join(ordinary, " ")
		if strings.Contains(b, chatTaskTool) || !strings.Contains(a, chatTaskTool) || strings.Contains(a, "dangerously") || strings.Contains(a, "skip-permissions") {
			t.Fatalf("%s lost permission boundary: %s", host, a)
		}
		switch host {
		case "codex":
			if !strings.Contains(a, `sandbox_mode="read-only"`) || !strings.Contains(a, url) || !strings.Contains(a, `enabled_tools=["submit_task_batch"]`) || !strings.Contains(a, `tools={submit_task_batch={approval_mode="approve"}}`) || !strings.Contains(a, "-a never") {
				t.Fatal(a)
			}
		case "claude":
			if !strings.Contains(a, url) || !strings.Contains(a, "--strict-mcp-config") || !strings.Contains(a, "Read,Glob,Grep,mcp__slate__submit_task_batch") {
				t.Fatal(a)
			}
		default:
			if !strings.Contains(a, "read,grep,find,ls,submit_task_batch") || !strings.Contains(a, "--no-extensions --extension /tmp/isolated.ts") {
				t.Fatal(a)
			}
		}
	}
}

func TestChatTaskMCPStagedMoveAndBoundedInvalidCalls(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	card, err := core.CreateCard(t.Context(), human, board.ID, kanban.CreateCardInput{Title: "Fixture move", ColumnID: flow.inbox})
	if err != nil {
		t.Fatal(err)
	}
	initial := chatSnapshot(t, core, board.ID)
	var column string
	for _, col := range initial.Columns {
		if col.ID == flow.todo {
			column = col.Name
		}
	}
	raw, err := json.Marshal(chatTaskBatch{Tasks: []chatTaskRequest{{Turn: "nonce", Action: "move", Key: card.Key, Column: column}}})
	if err != nil {
		t.Fatal(err)
	}
	// The create-only struct intentionally has extra zero fields after
	// marshaling; machine move requests must use exactly their own shape.
	stage, err := newChatTaskStage(initial, "nonce", "source")
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.stageAttempt(0, raw); err == nil {
		t.Fatal("move-specific schema accepted create fields")
	}
	moveRaw, err := json.Marshal(map[string]any{"tasks": []any{map[string]string{"turn": "nonce", "action": "move", "key": card.Key, "column": column}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.stageAttempt(0, moveRaw); err != nil {
		t.Fatal(err)
	}
	if err := stage.stageAttempt(0, moveRaw); err != nil {
		t.Fatalf("identical retry not idempotent: %v", err)
	}
	staged, p, _ := stage.finish()
	if p != "" || len(staged) != 1 {
		t.Fatal(p)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.inbox {
		t.Fatal("stage performed move")
	}
	moved, err := applyChatTaskRequests(t.Context(), core, core.CreateCard, initial, "source", "nonce", staged)
	if err != nil || len(moved) != 1 || moved[0].MovedTo != column {
		t.Fatalf("typed move failed: %+v %v", moved, err)
	}
	got, err = core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.todo {
		t.Fatal("explicit move not applied")
	}

	stage, err = newChatTaskStage(initial, "nonce", "source")
	if err != nil {
		t.Fatal(err)
	}
	for range chatTaskCorrections + 1 {
		if err := stage.stageAttempt(0, []byte(`{"tasks":null}`)); err == nil {
			t.Fatal("accepted malformed batch")
		}
	}
	if err := stage.stageAttempt(0, []byte(`{"tasks":[]}`)); err == nil {
		t.Fatal("exhausted session accepted a fifth submission")
	}
	if _, p, retry := stage.finish(); p == "" || retry {
		t.Fatal("invalid call budget not enforced")
	}
}

func TestChatTaskMCPDiscoveryOnlyExposesTypedBatch(t *testing.T) {
	core, _, board, _ := newDispatchTestBoard(t)
	stage, err := newChatTaskStage(chatSnapshot(t, core, board.ID), "nonce", "source")
	if err != nil {
		t.Fatal(err)
	}
	stage.begin()
	url, stop, err := serveDispatchTools(stage.handler())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var list struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	tools := list.Result.Tools
	if res.StatusCode != 200 || len(tools) != 1 || tools[0].Name != chatTaskTool || tools[0].InputSchema["type"] != "object" || tools[0].InputSchema["additionalProperties"] != false {
		t.Fatalf("unexpected discovery: %+v status=%d", tools, res.StatusCode)
	}
}

const chatFixtureNativeID = "74b6d38d-ae80-4d2a-92e1-1b013843b3c9"

// The real host subprocess is the test executable; only fixture data and local
// loopback MCP calls are used. It confirms the resume handle and read-only argv.
func TestChatTaskNativeFixtureProcess(t *testing.T) {
	scenario := os.Getenv("SLATE_CHAT_TASK_FIXTURE")
	if scenario == "" {
		t.Skip("synthetic subprocess only")
	}
	args := os.Args
	cmd := strings.Join(args, " ")
	// Catalog discovery is not a conversational invocation or correction.
	if strings.Contains(cmd, "debug models --bundled") {
		fmt.Println(`{"models":[{"slug":"fixture-model","visibility":"list"}]}`)
		return
	}
	state := os.Getenv("SLATE_CHAT_TASK_STATE")
	data, _ := os.ReadFile(state)
	n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	n++
	if err := os.WriteFile(state, []byte(strconv.Itoa(n)), 0600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, `sandbox_mode="read-only"`) || strings.Contains(cmd, "dangerously-bypass") {
		t.Fatal("lost read-only boundary")
	}
	if !strings.Contains(cmd, "app-server --stdio") || !strings.Contains(cmd, `approval_mode="approve"`) {
		t.Fatal("lost app-server scope")
	}
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	receive := func(method string) map[string]any {
		t.Helper()
		var row map[string]any
		if err := dec.Decode(&row); err != nil || row["method"] != method {
			t.Fatalf("expected %s: %+v %v", method, row, err)
		}
		return row
	}
	respond := func(row map[string]any, result any) {
		if err := enc.Encode(map[string]any{"id": row["id"], "result": result}); err != nil {
			t.Fatal(err)
		}
	}
	respond(receive("initialize"), map[string]any{})
	receive("initialized")
	var threadRequest map[string]any
	if err := dec.Decode(&threadRequest); err != nil {
		t.Fatal(err)
	}
	threadParams := mapValue(threadRequest, "params")
	if threadParams["sandbox"] != "read-only" || threadParams["approvalPolicy"] != "never" {
		t.Fatal("lost permission policy")
	}
	if n > 1 || threadRequest["method"] == "thread/resume" {
		if threadRequest["method"] != "thread/resume" || threadParams["threadId"] != chatFixtureNativeID {
			t.Fatal("wrong recovery session")
		}
	} else if threadRequest["method"] != "thread/start" || threadParams["threadSource"] != "user" {
		t.Fatal("wrong new thread")
	}
	respond(threadRequest, map[string]any{"thread": map[string]any{"id": chatFixtureNativeID}, "sandbox": map[string]any{"type": "readOnly", "networkAccess": false}, "approvalPolicy": "never", "cwd": threadParams["cwd"]})
	turnRequest := receive("turn/start")
	turnParams := mapValue(turnRequest, "params")
	if turnParams["threadId"] != chatFixtureNativeID || turnParams["model"] == "" || turnParams["approvalPolicy"] != "never" {
		t.Fatal("wrong turn")
	}
	prompt := stringValue(listValue(turnParams, "input")[0].(map[string]any), "text")
	respond(turnRequest, map[string]any{"turn": map[string]any{"id": "turn-id"}})

	nonceFile := state + ".nonce"
	nonceBytes, _ := os.ReadFile(nonceFile)
	nonce := string(nonceBytes)
	if n == 1 {
		_, rest, ok := strings.Cut(prompt, `"turn":"`)
		if !ok {
			t.Fatal("missing turn context")
		}
		nonce, _, _ = strings.Cut(rest, `"`)
		if err := os.WriteFile(nonceFile, []byte(nonce), 0600); err != nil {
			t.Fatal(err)
		}
	} else if !strings.Contains(prompt, "Task batch format correction") {
		t.Fatal("missing correction prompt")
	}
	var url string
	for _, arg := range args {
		if strings.Contains(arg, "enabled_tools=[\"submit_task_batch\"]") {
			_, rest, _ := strings.Cut(arg, "url=")
			value, _, _ := strings.Cut(rest, ",enabled_tools=")
			if err := json.Unmarshal([]byte(value), &url); err != nil {
				t.Fatal(err)
			}
		}
	}
	if url == "" {
		t.Fatal("missing isolated task MCP server")
	}
	if !strings.Contains(cmd, `tools={submit_task_batch={approval_mode="approve"}}`) {
		// Simulate actual Codex permission gate, which runs before HTTP.
		fmt.Println(`{"type":"thread.started","thread_id":"` + chatFixtureNativeID + `"}`)
		fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"MCP tool call requires approval, but approval policy is never"}}`)
		return
	}
	if scenario != "fenced-only" {
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || !bytes.Contains(data, []byte(chatTaskTool)) {
			t.Fatalf("scoped task discovery failed: %s %v", data, err)
		}
	}
	if scenario == "rapid-invalid" {
		// Emit the actual native ID before submitting four bad tool calls in
		// the same process. Without active cancellation this host sleeps 60s.

		for i := 1; i <= 4; i++ {
			if err := os.WriteFile(state+".toolcalls", []byte(strconv.Itoa(i)), 0600); err != nil {
				t.Fatal(err)
			}
			body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_task_batch","arguments":{"tasks":null}}}`
			req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || !bytes.Contains(data, []byte(`"isError":true`)) {
				t.Fatalf("tool rejection not returned: %s %v", data, err)
			}
		}
		respond(receive("turn/interrupt"), map[string]any{})
		_ = enc.Encode(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": chatFixtureNativeID, "turn": map[string]any{"id": "turn-id", "status": "interrupted"}}})
		return
	}
	if (scenario != "missing" || n > 1) && scenario != "fenced-only" && scenario != "discovered-missing" {
		request := chatTaskRequest{Turn: nonce, Title: "Fixture", Description: "plan", Acceptance: []string{"check"}, Risk: "low", EvidenceType: "backend", After: []int{}, ExistingKeys: []string{}}
		tasks := []chatTaskRequest{request}
		if scenario == "empty" {
			tasks = []chatTaskRequest{}
		}
		if scenario == "partial" {
			tasks = append(tasks, request)
		}
		raw, err := json.Marshal(chatTaskBatch{Tasks: tasks})
		if err != nil {
			t.Fatal(err)
		}
		invalid := scenario == "exhausted" || scenario == "malformed" && n == 1
		if invalid {
			raw = []byte(`{"tasks":[],"extra":true}`)
		}
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_task_batch","arguments":%s}}`, raw)
		req, err := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		var envelope struct {
			Result struct {
				IsError bool `json:"isError"`
			} `json:"result"`
			Error any `json:"error"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil || response.StatusCode != 200 || envelope.Error != nil || envelope.Result.IsError != invalid {
			t.Fatalf("MCP result unexpected: %s, %v", data, err)
		}
	}
	reply := "Visible answer"
	if scenario == "fenced-only" {
		reply += "\n```slate-task\n[]\n```"
	}
	if scenario != "valid-no-prose" {
		_ = enc.Encode(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": chatFixtureNativeID, "turnId": "turn-id", "item": map[string]any{"type": "agentMessage", "text": reply}}})
	}
	_ = enc.Encode(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": chatFixtureNativeID, "turn": map[string]any{"id": "turn-id", "status": "completed"}}})
}

func TestChatTaskMCPNativeCorrectionAndCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"valid", "valid-no-prose", "malformed", "missing", "discovered-missing", "exhausted", "empty", "partial", "fenced-only", "rapid-invalid"} {
		t.Run(scenario, func(t *testing.T) {
			core, _, board, _ := newDispatchTestBoard(t)
			root := t.TempDir()
			bin := filepath.Join(root, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			// Shell preserves native argv and stdin for the synthetic Go CLI.
			script := "#!/bin/sh\nexec " + strconv.Quote(exe) + " -test.run='^TestChatTaskNativeFixtureProcess$' -- \"$@\"\n"
			if scenario == "rapid-invalid" {
				// Unbuffered native protocol: the deliberate stop occurs before
				// the child could print its final message or wrapper log.
				script = "#!/bin/sh\nexec " + strconv.Quote(exe) + " -test.run='^TestChatTaskNativeFixtureProcess$' -- \"$@\"\n"
			}
			if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(root, "calls")
			t.Setenv("SLATE_CHAT_TASK_FIXTURE", scenario)
			t.Setenv("SLATE_CHAT_TASK_STATE", state)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			writes := 0
			create := func(ctx context.Context, actor kanban.Actor, id int64, in kanban.CreateCardInput) (*kanban.Card, error) {
				writes++
				if scenario == "partial" && writes == 2 {
					return nil, fmt.Errorf("synthetic transaction error")
				}
				return core.CreateCard(ctx, actor, id, in)
			}
			b := &chatBridge{config: root, ctx: t.Context(), core: core, createTask: create}
			started := time.Now()
			res, err := b.run(t.Context(), chatTurn{Profile: testDispatchProfile("codex"), TaskBoardID: board.ID, Prompt: "Create authorized fixture task"})
			if err != nil {
				trace, _ := os.ReadFile(state + ".log")
				t.Fatalf("%v; fixture output: %s", err, trace)
			}
			data, err := os.ReadFile(state)
			if err != nil {
				t.Fatal(err)
			}
			n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
			got, err := core.BoardSnapshot(t.Context(), board.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantCalls, wantCards, wantWrites := 1, 1, 1
			wantError := false
			switch scenario {
			case "malformed", "missing":
				wantCalls = 2
			case "exhausted":
				wantCalls = 4
				wantCards = 0
				wantWrites = 0
				wantError = true
			case "fenced-only":
				wantCards = 0
				wantWrites = 0
				wantError = true
				if !strings.Contains(res.TaskError, "not discovered") {
					t.Fatalf("expected startup diagnosis: %q", res.TaskError)
				}
			case "discovered-missing":
				wantCalls = 2
				if !strings.Contains(res.TaskError, "same-session recovery exhausted") {
					t.Fatalf("missing one-shot recovery diagnosis: %q", res.TaskError)
				}
				wantCards = 0
				wantWrites = 0
				wantError = true
			case "rapid-invalid":
				wantCards = 0
				wantWrites = 0
				wantError = true
				data, err := os.ReadFile(state + ".toolcalls")
				if err != nil || string(data) != "4" || time.Since(started) > 10*time.Second || !strings.Contains(res.TaskError, "task batch schema") || !strings.Contains(res.TaskError, "3/3") {
					t.Fatalf("native host not promptly stopped with actual reason: %s %v %v %+v", data, err, time.Since(started), res)
				}
			case "empty":
				wantCards = 0
				wantWrites = 0
			case "partial":
				wantWrites = 2
				wantError = true
			}
			if n != wantCalls || writes != wantWrites || len(got.Cards) != wantCards || len(res.Tasks) != wantCards || (res.TaskError != "") != wantError || res.NativeID != chatFixtureNativeID {
				t.Fatalf("calls=%d writes=%d cards=%d result=%+v", n, writes, len(got.Cards), res)
			}
			if scenario == "exhausted" && !strings.Contains(res.TaskError, "3/3") {
				t.Fatalf("budget not visible: %q", res.TaskError)
			}
			if scenario == "partial" && !strings.Contains(res.TaskError, "transaction error") {
				t.Fatal("partial result missing actual write error")
			}
		})
	}
}

// A native CLI normally reports its physical cwd, while the Slate config can
// be reached through a symlink. macOS /var -> /private/var is a real example.
func TestChatTaskResumePhysicalWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	core, human, _, _ := newDispatchTestBoard(t)
	board, err := core.CreateBoard(t.Context(), human, kanban.CreateBoardInput{Name: "Empty project", Slug: "EMPTYCHAT"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	physical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "config-link")
	if err := os.Symlink(physical, config); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(physical, "chat-workspace")
	other := filepath.Join(physical, "another-project")
	bin, history := filepath.Join(physical, "bin"), filepath.Join(physical, "history")
	for _, dir := range []string{workspace, other, bin, history} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexec " + strconv.Quote(exe) + " -test.run='^TestChatTaskNativeFixtureProcess$' -- \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "calls")
	t.Setenv("SLATE_CHAT_TASK_FIXTURE", "empty")
	t.Setenv("SLATE_CHAT_TASK_STATE", state)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	session := filepath.Join(history, "rollout.jsonl")
	seed := func(dir string) {
		t.Helper()
		row, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]string{"id": chatFixtureNativeID, "cwd": dir}})
		data := string(row) + "\n" + `{"type":"response_item","payload":{"type":"message","role":"user","content":"Initial conversation"}}` + "\n"
		if err := os.WriteFile(session, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	seed(workspace)
	bridge := func() *chatBridge {
		return &chatBridge{config: config, ctx: t.Context(), roots: []chatSourceRoot{{"codex", history}}, core: core, createTask: core.CreateCard}
	}
	turn := chatTurn{Profile: testDispatchProfile("codex"), TaskBoardID: board.ID, Prompt: "Continue the conversation", SourceID: chatID("codex", session, chatFixtureNativeID)}
	got, err := bridge().run(t.Context(), turn)
	if err != nil || got.NativeID != chatFixtureNativeID || got.TaskError != "" || got.Reply != "Visible answer" || len(got.Tasks) != 0 {
		t.Fatalf("same physical workspace rejected: %+v %v", got, err)
	}
	seed(other)
	if _, err := bridge().run(t.Context(), turn); err == nil || !strings.Contains(err.Error(), "different project") {
		t.Fatalf("cross-project resume accepted: %v", err)
	}
	if raw, err := os.ReadFile(state); err != nil || string(raw) != "1" {
		t.Fatalf("unexpected additional native invocation: %s %v", raw, err)
	}
	if sameChatDirectory(filepath.Join(root, "missing"), filepath.Join(root, "missing")) {
		t.Fatal("nonexistent directory treated as same workspace")
	}
}

func TestChatTaskMCPExplicitEvidence(t *testing.T) {
	core, _, board, _ := newDispatchTestBoard(t)
	initial := chatSnapshot(t, core, board.ID)
	stage, err := newChatTaskStage(initial, "nonce", "source")
	if err != nil {
		t.Fatal(err)
	}
	valid := `{"tasks":[{"turn":"nonce","title":"UI fixture","description":"plan","acceptance":["test"],"risk":"low","evidence_type":"interaction","after":[],"existing_keys":[]}]}`
	if err = stage.stageAttempt(0, []byte(strings.Replace(valid, `"evidence_type":"interaction",`, "", 1))); err == nil {
		t.Fatal("missing evidence_type accepted")
	}
	if err = stage.stageAttempt(0, []byte(valid)); err != nil {
		t.Fatal(err)
	}
	requests, problem, _ := stage.finish()
	if problem != "" {
		t.Fatal(problem)
	}
	made, err := applyChatTaskRequests(t.Context(), core, core.CreateCard, initial, "source", "nonce", requests)
	if err != nil || len(made) != 1 {
		t.Fatalf("apply: %v %+v", err, made)
	}
	got, err := core.GetCardDetail(t.Context(), made[0].ID)
	if err != nil || got.EvidenceType != "interaction" || got.DeliveryScope != nil {
		t.Fatalf("planned evidence type did not persist: %+v %v", got, err)
	}
}
