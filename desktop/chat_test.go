package desktop

import (
	"archive/zip"
	"context"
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

func TestExportChatSelectedBranch(t *testing.T) {
	data := `[{"id":"web-id","title":"Web history","current_node":"a","mapping":{"u":{"parent":null,"message":{"author":{"role":"user"},"content":{"parts":["hello"]}}},"a":{"parent":"u","message":{"author":{"role":"assistant"},"content":{"parts":["world"]}}},"b":{"parent":"u","message":{"author":{"role":"assistant"},"content":{"parts":["wrong branch"]}}}}}]`
	rows, err := parseExportChats("/tmp/conversations.json", "chatgpt", strings.NewReader(data), time.Now())
	if err != nil || len(rows) != 1 || rows[0].Resumable || len(rows[0].Messages) != 2 || rows[0].Messages[1].Text != "world" {
		t.Fatalf("%+v %v", rows, err)
	}
}

func TestChatCommandsRespectNativeSessionsAndPermissions(t *testing.T) {
	id := "12345678-1234-4234-8234-123456789abc"
	for _, host := range []string{"codex", "claude", "pi", "on-my-pi"} {
		source := &chatHistoryItem{NativeID: id, path: "/tmp/session.jsonl"}
		args, err := chatCommand(dispatchProfile{Host: host, Model: "test-model"}, source, "/project", "/tmp/chat", "/tmp/prompt.md")
		if err != nil || slices.Contains(args, "--dangerously-bypass-approvals-and-sandbox") || slices.Contains(args, "--dangerously-skip-permissions") || !slices.Contains(args, "test-model") {
			t.Fatalf("%s %v %v", host, args, err)
		}
		if (host == "codex" || host == "claude") && !slices.Contains(args, id) {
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
	ctx, finish := first.start(t.Context(), dispatchTranscriptKey{7, 8}, "development", "codex", "model-id")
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
case " $* " in *" exec resume "*" ` + id + ` "*) ;; *) exit 4;; esac
case " $* " in *"sandbox_mode=\"read-only\""*) ;; *) exit 5;; esac
read prompt
[ "$prompt" = "Continue planning" ] || exit 6
printf '%s\n' '{"type":"thread.started","thread_id":"` + id + `"}' '{"type":"item.completed","item":{"type":"agent_message","text":"Plan continued"}}'
`
	// The script fixture receives actual argv and stdin, but never runs a provider.
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	b := &chatBridge{config: root, roots: []chatSourceRoot{{"codex", root}}, ctx: t.Context()}
	res, err := b.run(t.Context(), chatTurn{Profile: dispatchProfile{Host: "codex"}, SourceID: chatID("codex", history, id), Prompt: "Continue planning"})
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
func TestChatExportZipAutomaticallyIndexed(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "export.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create("conversations.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(`[{"id":"c","title":"Exported","current_node":"u","mapping":{"u":{"message":{"author":{"role":"user"},"content":{"parts":["hello"]}}}}}]`))
	other, _ := z.Create("private.json")
	_, _ = other.Write([]byte("not a conversation"))
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	index := discoverChatHistory([]chatSourceRoot{{"chatgpt", root}})
	if len(index) != 1 || index[0].Title != "Exported" || index[0].Resumable {
		t.Fatalf("%+v", index)
	}
}
