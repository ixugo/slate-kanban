package desktop

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slate-kanban/internal/core/kanban"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNativeChatHistoryParsing(t *testing.T) {
	id := "12345678-1234-4234-8234-123456789abc"
	for _, tc := range []struct{ host, data string }{
		{"codex", `{"type":"session_meta","payload":{"id":"ID","cwd":"/project"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Plan UI"}]}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Use a sidebar"}]}}
{"type":"response_item","payload":{"type":"function_call","arguments":"SECRET"}}`},
		{"claude", `{"type":"user","sessionId":"ID","cwd":"/project","message":{"role":"user","content":"Plan UI"}}
{"type":"assistant","sessionId":"ID","message":{"role":"assistant","content":[{"type":"thinking","thinking":"SECRET"},{"type":"text","text":"Use a sidebar"}]}}`},
		{"pi", `{"type":"session","id":"ID","cwd":"/project"}
{"type":"message","message":{"role":"user","content":[{"type":"text","text":"Plan UI"}]}}
{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"Use a sidebar"},{"type":"toolCall","arguments":"SECRET"}]}}`},
	} {
		t.Run(tc.host, func(t *testing.T) {
			r, err := parseNativeChat("/tmp/history.jsonl", tc.host, strings.NewReader(strings.ReplaceAll(tc.data, "ID", id)), time.Now())
			if err != nil || r.NativeID != id || r.Directory != "/project" || !r.Resumable || r.Title != "Plan UI" || len(r.Messages) != 2 || r.Messages[1].Text != "Use a sidebar" {
				t.Fatalf("%+v %v", r, err)
			}
			if r.ID != chatID(tc.host, "/archive/new.jsonl", id) {
				t.Fatal("ID should survive archival")
			}
		})
	}
}

func TestChatCommandsRespectNativeSessionsAndPermissions(t *testing.T) {
	id := "12345678-1234-4234-8234-123456789abc"
	for _, host := range []string{"codex", "claude", "pi", "on-my-pi"} {
		source := &chatHistoryItem{NativeID: id, path: "/tmp/session.jsonl"}
		args, err := chatCommand(dispatchProfile{Host: host, Model: "test-model"}, source, "/project", "/tmp/chat", "/tmp/prompt.md")
		if err != nil || slices.Contains(args, "--dangerously-bypass-approvals-and-sandbox") || slices.Contains(args, "--dangerously-skip-permissions") || (host != "codex" && !slices.Contains(args, "test-model")) {
			t.Fatalf("%s %v %v", host, args, err)
		}
		if host == "claude" && !slices.Contains(args, id) {
			t.Fatalf("%s missing native ID: %v", host, args)
		}
		if (host == "pi" || host == "on-my-pi") && !slices.Contains(args, source.path) {
			t.Fatalf("%s missing path: %v", host, args)
		}
	}
}

func TestChatBridgeLocalHistoryAndIsolation(t *testing.T) {
	root := t.TempDir()
	const raw = `{"type":"session","id":"pi-session","cwd":"/project"}
{"type":"message","message":{"role":"user","content":"hello"}}
{"type":"message","message":{"role":"assistant","content":"answer"}}`
	if err := os.WriteFile(filepath.Join(root, "session.jsonl"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "auth.json"), []byte("do not read"), 0600); err != nil {
		t.Fatal(err)
	}
	b := &chatBridge{path: "/private", roots: []chatSourceRoot{{"pi", root}}, ctx: context.Background()}
	h := b.wrap("http://localhost", http.NotFoundHandler())
	do := func(query, origin, peer, header string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://localhost/private?"+query, nil)
		r.RemoteAddr = peer
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Slate-Desktop", header)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, w := range []*httptest.ResponseRecorder{
		do("action=history", "http://evil", "127.0.0.1:9999", "chat"),
		do("action=history", "http://localhost", "192.0.2.7:9999", "chat"),
		do("action=history", "http://localhost", "127.0.0.1:9999", ""),
	} {
		if w.Code != 403 {
			t.Fatalf("leaked history: %d", w.Code)
		}
	}
	w := do("action=history&host=pi", "", "127.0.0.1:9999", "chat")
	var list struct {
		Items []chatHistoryItem `json:"items"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "answer") || strings.Contains(w.Body.String(), root) {
		t.Fatal("must not include transcript or file path in index")
	}
	w = do("action=messages&id="+list.Items[0].ID, "", "127.0.0.1:9999", "chat")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "answer") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w = do("action=history&host=claude", "", "127.0.0.1:9999", "chat"); !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatal(w.Body.String())
	}
}

func TestChatReply(t *testing.T) {
	id, reply := chatReply("codex", []byte(`{"type":"thread.started","thread_id":"abc"}
{"type":"item.completed","item":{"type":"agent_message","text":"hello"}}`))
	if id != "abc" || reply != "hello" {
		t.Fatal(id, reply)
	}
	id, reply = chatReply("claude", []byte(`{"session_id":"abc","result":"hello","is_error":false}`))
	if id != "abc" || reply != "hello" {
		t.Fatal(id, reply)
	}
}

func TestDispatchMetricsPersistOnlyStructuredResults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.json")
	var first dispatchTranscripts
	first.initMetrics(path)
	ctx, finish := first.start(t.Context(), dispatchTranscriptKey{7, 8}, "development", dispatchProfile{Host: "codex", Model: "model-id"})
	recordDispatchOutcome(ctx, "ready")
	finish(nil)
	var restored dispatchTranscripts
	restored.initMetrics(path)
	rows := restored.metricsSnapshot()
	if len(rows) != 1 || rows[0].BoardID != 7 || rows[0].CardID != 8 || rows[0].Model != "model-id" || rows[0].Outcome != "ready" || rows[0].State != "finished" {
		t.Fatalf("%+v", rows)
	}
}

func TestChatRunResumesNativeToolWithSyntheticCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	id := "12345678-1234-4234-8234-123456789abc"
	history := filepath.Join(root, "session.jsonl")
	raw := `{"type":"session_meta","payload":{"id":"` + id + `","cwd":"` + root + `"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":"Initial planning"}}
`
	if err := os.WriteFile(history, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case " $* " in *" app-server --stdio "*) ;; *) exit 4;; esac
case " $* " in *"sandbox_mode=\"read-only\""*) ;; *) exit 5;; esac
read init
printf '%s\n' '{"id":1,"result":{}}'
read initialized
read resume
case "$resume" in *'"method":"thread/resume"'*'"threadId":"` + id + `"'*) ;; *) exit 6;; esac
printf '%s\n' '{"id":2,"result":{"thread":{"id":"` + id + `"},"sandbox":{"type":"readOnly","networkAccess":false},"approvalPolicy":"never","cwd":"` + root + `"}}'
read turn
case "$turn" in *"Continue planning"*) ;; *) exit 7;; esac
printf '%s\n' '{"id":3,"result":{"turn":{"id":"test-turn"}}}' '{"method":"item/completed","params":{"threadId":"` + id + `","turnId":"test-turn","item":{"type":"agentMessage","text":"Plan continued"}}}' '{"method":"turn/completed","params":{"threadId":"` + id + `","turn":{"id":"test-turn","status":"completed"}}}'

`
	// The script fixture receives actual argv and stdin, but never runs a provider.
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	b := &chatBridge{config: root, roots: []chatSourceRoot{{"codex", root}}, ctx: t.Context()}
	turn := chatTurn{Profile: dispatchProfile{Host: "codex"}, SourceID: chatID("codex", history, id), Prompt: "Continue planning"}
	if _, err := b.run(t.Context(), turn); err == nil || err.Error() != "choose a chat tool and model" {
		t.Fatalf("missing model must be rejected: %v", err)
	}
	turn.Profile.Model = "test-model"
	res, err := b.run(t.Context(), turn)
	if err != nil || res.NativeID != id || res.Reply != "Plan continued" {
		t.Fatalf("%+v %v", res, err)
	}
}
func TestExplicitWorkflowRolesPermitRenamedStages(t *testing.T) {
	roles := []string{"inbox", "todo", "development", "review", "done"}
	var cols []*kanban.Column
	for i, role := range roles {
		col := &kanban.Column{ID: int64(i + 1), Sort: int64(i + 1), Name: "Custom " + role, WorkflowStage: role, IsDone: i == 4}
		if i < 4 {
			col.NextColumnID = int64(i + 2)
		}
		cols = append(cols, col)
	}
	flow, err := templateFlow(cols)
	if err != nil || flow.review != 4 || flow.done != 5 {
		t.Fatalf("%+v %v", flow, err)
	}
	cols[3].WorkflowStage = "todo"
	if _, err = templateFlow(cols); err == nil {
		t.Fatal("accepted duplicate stage")
	}
}

func TestPiHistoryUsesActiveBranch(t *testing.T) {
	raw := `{"type":"session","id":"session","cwd":"/project"}
{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"initial"}}
{"type":"message","id":"old","parentId":"u","message":{"role":"assistant","content":"discarded branch"}}
{"type":"message","id":"new","parentId":"u","message":{"role":"assistant","content":"active branch"}}
`
	got, err := parseNativeChat("/tmp/pi.jsonl", "pi", strings.NewReader(raw), time.Now())
	if err != nil || len(got.Messages) != 2 || got.Messages[1].Text != "active branch" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestCodexTitleSkipsInjectedContextAndUsesUserEvent(t *testing.T) {
	const data = `{"type":"session_meta","payload":{"id":"session","cwd":"/project"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /project\nDeveloper instructions"}]}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>\n<cwd>/project</cwd>\n</environment_context>"}]}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix the history title"}]}}
{"type":"event_msg","payload":{"type":"user_message","message":"修复 Codex 历史标题"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Done"}]}}`
	for _, indexOnly := range []bool{true, false} {
		r, err := readNativeChat("/tmp/codex.jsonl", "codex", strings.NewReader(data), time.Now(), indexOnly)
		if err != nil || r.Title != "修复 Codex 历史标题" || len(r.Messages) == 0 || r.Messages[0].Text != "Fix the history title" {
			t.Fatalf("indexOnly=%v: %+v %v", indexOnly, r, err)
		}
	}
	legacy := strings.ReplaceAll(data, `{"type":"event_msg","payload":{"type":"user_message","message":"修复 Codex 历史标题"}}`, "")
	r, err := readNativeChat("/tmp/codex.jsonl", "codex", strings.NewReader(legacy), time.Now(), true)
	if err != nil || r.Title != "Fix the history title" {
		t.Fatalf("legacy fallback: %+v %v", r, err)
	}
}

func TestCodexNativeSessionIndexTitleUpdatesCachedHistory(t *testing.T) {
	home := t.TempDir()
	active, archive := filepath.Join(home, "sessions"), filepath.Join(home, "archived_sessions")
	for _, dir := range []string{active, archive} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	raw := `{"type":"session_meta","payload":{"id":"native-session","cwd":"/project"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":"# AGENTS.md\nProject rules"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":"Original prompt"}}`
	if err := os.WriteFile(filepath.Join(active, "rollout.jsonl"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(home, "session_index.jsonl")
	writeIndex := func(title string) {
		t.Helper()
		if err := os.WriteFile(index, []byte("{\"id\":\"native-session\",\"thread_name\":\""+title+"\"}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	roots := []chatSourceRoot{{"codex", active}, {"codex", archive}}
	cache := map[string]chatIndexEntry{}
	for _, title := range []string{"Native generated title", "Renamed title"} {
		writeIndex(title)
		rows := cachedChatHistory(roots, cache)
		if len(rows) != 1 || rows[0].Title != title || rows[0].NativeID != "native-session" || !rows[0].Resumable {
			t.Fatalf("%+v", rows)
		}
	}
	writeIndex("# AGENTS.md")
	stale := cachedChatHistory(roots, cache)
	if len(stale) != 1 || stale[0].Title != "Original prompt" {
		t.Fatalf("context title should be ignored: %+v", stale)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	rows := cachedChatHistory(roots, cache)
	if len(rows) != 1 || rows[0].Title != "Original prompt" {
		t.Fatalf("%+v", rows)
	}
}

func TestChatOnlyExposesNativeHosts(t *testing.T) {
	for _, h := range chatHostList() {
		if h.ID == "chatgpt" || h.ID == "claude-web" {
			t.Fatalf("removed host exposed: %+v", h)
		}
	}
	for _, r := range chatRoots(t.TempDir(), t.TempDir()) {
		if r.host == "chatgpt" || r.host == "claude-web" {
			t.Fatalf("removed source exposed: %+v", r)
		}
	}
}

func TestRemovedWebChatSourcesAreNotReadOrDeleted(t *testing.T) {
	config := t.TempDir()
	root := filepath.Join(config, "chat-history", "chatgpt")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	export := filepath.Join(root, "conversations.json")
	if err := os.WriteFile(export, []byte(`[{"id":"old-export","title":"Old web conversation"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SLATE_CHATGPT_HISTORY_DIR", root)
	b := newChatBridge(t.Context(), config, nil)
	// Add a stale source explicitly, as an old configuration might have done.
	b.roots = []chatSourceRoot{{"chatgpt", root}, {"claude-web", root}}
	if rows := b.history(true); len(rows) != 0 {
		t.Fatalf("web export unexpectedly indexed: %+v", rows)
	}
	h := b.wrap("http://localhost", http.NotFoundHandler())
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		r := httptest.NewRequest(method, "http://localhost"+b.path+"?action=sources", strings.NewReader("{}"))
		r.RemoteAddr = "127.0.0.1:9999"
		r.Header.Set("X-Slate-Desktop", "chat")
		r.Header.Set("Origin", "http://localhost")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Fatalf("removed source endpoint returned %d", w.Code)
		}
	}
	if _, err := os.Stat(export); err != nil {
		t.Fatalf("existing user export should remain untouched: %v", err)
	}
}

func TestChatRequiresBoardBeforeOpeningStream(t *testing.T) {
	b := &chatBridge{path: "/private", ctx: t.Context()}
	h := b.wrap("http://localhost", http.NotFoundHandler())
	r := httptest.NewRequest("POST", "http://localhost/private", strings.NewReader(`{"prompt":"create a card","directory":"/tmp"}`))
	r.RemoteAddr = "127.0.0.1:9999"
	r.Header.Set("Origin", "http://localhost")
	r.Header.Set("X-Slate-Desktop", "chat")
	r.Header.Set("Accept", "application/x-ndjson")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Select a project") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSteerBoundToCurrentTurn(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &chatBridge{path: "/chat", steering: &chatSteering{key: "current", remaining: 256, cancel: cancel}}
	handler := b.wrap("http://localhost", http.NotFoundHandler())
	post := func(key string) int {
		r := httptest.NewRequest(http.MethodPost, "http://localhost/chat?action=steer", strings.NewReader(`{"turn_id":"`+key+`","text":"adjust scope"}`))
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Origin", "http://localhost")
		r.Header.Set("X-Slate-Desktop", "chat")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	if status := post("stale"); status != 409 || ctx.Err() != nil {
		t.Fatal(status, ctx.Err())
	}
	if status := post("current"); status != 200 || ctx.Err() == nil || len(b.steering.pending) != 1 {
		t.Fatal(status, ctx.Err())
	}
	b.steering = nil
	if status := post("current"); status != 409 {
		t.Fatal(status)
	}
}

// Archive filtering must honor both filesystem archival and the native DB's
// current flag, even if the active rollout bytes and mtime are unchanged.
func TestCodexArchiveFilterTracksNativeState(t *testing.T) {
	home := t.TempDir()
	active, archive, claude := filepath.Join(home, "sessions"), filepath.Join(home, "archived_sessions"), filepath.Join(t.TempDir(), "projects")
	for _, dir := range []string{active, archive, claude} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeCodex := func(path, id string) {
		t.Helper()
		raw := `{"type":"session_meta","payload":{"id":"` + id + `","cwd":"/project"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":"Example"}}`
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	activeRollout := filepath.Join(active, "active.jsonl")
	moveRollout := filepath.Join(active, "move.jsonl")
	writeCodex(activeRollout, "marked")
	writeCodex(moveRollout, "moved")
	writeCodex(filepath.Join(archive, "already-archived.jsonl"), "archived-file")
	if err := os.WriteFile(filepath.Join(claude, "other.jsonl"), []byte(`{"type":"user","sessionId":"marked","cwd":"/project","message":{"role":"user","content":"Example"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, query := range []string{
		"PRAGMA journal_mode=WAL",
		"CREATE TABLE threads (id TEXT PRIMARY KEY, archived INTEGER NOT NULL)",
		"INSERT INTO threads(id, archived) VALUES ('marked',0),('moved',0)",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	roots := []chatSourceRoot{{"codex", active}, {"codex", archive}, {"claude", claude}}
	cache := map[string]chatIndexEntry{}
	assertSeen := func(want ...string) {
		t.Helper()
		rows := cachedChatHistory(roots, cache)
		got := make([]string, 0, len(rows))
		for _, row := range rows {
			got = append(got, row.Host+"/"+row.NativeID)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("visible=%v want=%v", got, want)
		}
	}
	assertSeen("codex/marked", "codex/moved", "claude/marked")
	if _, err := db.Exec("UPDATE threads SET archived=1 WHERE id='marked'"); err != nil {
		t.Fatal(err)
	}
	archivedRollout := filepath.Join(archive, "move.jsonl")
	if err := os.Rename(moveRollout, archivedRollout); err != nil {
		t.Fatal(err)
	}
	assertSeen("claude/marked")
	for _, file := range []string{activeRollout, archivedRollout, filepath.Join(archive, "already-archived.jsonl")} {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("archive filtering deleted %s: %v", file, err)
		}
	}
	if _, err := db.Exec("UPDATE threads SET archived=0 WHERE id='marked'"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(archivedRollout, moveRollout); err != nil {
		t.Fatal(err)
	}
	assertSeen("codex/marked", "codex/moved", "claude/marked")
}

func TestCodexArchiveUsesNewestStateAndPreservesUnknown(t *testing.T) {
	home := t.TempDir()
	active := filepath.Join(home, "sessions")
	if err := os.MkdirAll(active, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"type":"session_meta","payload":{"id":"native-session","cwd":"/project"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":"Example"}}`
	if err := os.WriteFile(filepath.Join(active, "chat.jsonl"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	writeState := func(name, schema string) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(schema); err != nil {
			t.Fatal(err)
		}
	}
	writeState("state_5.sqlite", "CREATE TABLE threads (id TEXT PRIMARY KEY, archived INTEGER); INSERT INTO threads VALUES ('native-session',1)")
	roots := []chatSourceRoot{{"codex", active}}
	cache := map[string]chatIndexEntry{}
	if rows := cachedChatHistory(roots, cache); len(rows) != 0 {
		t.Fatalf("archive flag was ignored: %+v", rows)
	}
	writeState("state_6.sqlite", "CREATE TABLE threads (id TEXT PRIMARY KEY, archived INTEGER); INSERT INTO threads VALUES ('native-session',0)")
	if rows := cachedChatHistory(roots, cache); len(rows) != 1 {
		t.Fatalf("obsolete state hid restored session: %+v", rows)
	}
	writeState("state_7.sqlite", "CREATE TABLE different_schema (id TEXT)")
	if rows := cachedChatHistory(roots, cache); len(rows) != 1 {
		t.Fatalf("unknown state must not hide active file: %+v", rows)
	}
}
