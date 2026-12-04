package desktop

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeChatGPTExport(t *testing.T, path, id, title string, updated int64) {
	t.Helper()
	raw, err := json.Marshal([]map[string]any{{
		"id": id, "title": title, "update_time": updated, "current_node": "u",
		"mapping": map[string]any{"u": map[string]any{"message": map[string]any{
			"author": map[string]any{"role": "user"}, "content": map[string]any{"parts": []string{"conversation text"}},
		}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestHistorySourcesPersistAndAutomaticallyRefresh(t *testing.T) {
	config, root := t.TempDir(), t.TempDir()
	p := filepath.Join(root, "conversations-000.json")
	writeChatGPTExport(t, p, "first", "First conversation", 10)
	// A valid-looking conversation in a file not identified as an official
	// conversation export must not accidentally become part of history.
	writeChatGPTExport(t, filepath.Join(root, "auth.json"), "private", "Unrelated data", 20)
	b := &chatBridge{config: config, path: "/private", ctx: t.Context()}
	handler := b.wrap("http://localhost", http.NotFoundHandler())
	do := func(method, action, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost/private?action="+action, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:9999"
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Slate-Desktop", "chat")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	settings := chatExportSources{ChatGPT: root}
	raw, _ := json.Marshal(settings)
	if w := do("POST", "sources", "http://evil", string(raw)); w.Code != 403 {
		t.Fatal("foreign-origin write accepted")
	}
	if w := do("POST", "sources", "", string(raw)); w.Code != 403 {
		t.Fatal("missing origin accepted")
	}
	if w := do("POST", "sources", "http://localhost", string(raw)); w.Code != 200 {
		t.Fatal(w.Body)
	}
	got := loadChatExportSources(config)
	if got != settings {
		t.Fatalf("%+v", got)
	}
	if items := b.history(false); len(items) != 1 || items[0].Title != "First conversation" {
		t.Fatalf("%+v", items)
	}
	// Simulate the normal 30-second UI refresh; no import or additional
	// authorization is required after the user selects the folder.
	writeChatGPTExport(t, filepath.Join(root, "conversations-001.json"), "second", "Second conversation", 30)
	b.indexed = time.Now().Add(-31 * time.Second)
	if items := b.history(false); len(items) != 2 || items[0].Title != "Second conversation" {
		t.Fatalf("%+v", items)
	}
	// Updated export copies are deduplicated by native conversation ID and
	// the provider's conversation update time, not filesystem copy time.
	writeChatGPTExport(t, filepath.Join(root, "conversations-002.json"), "first", "Older copy", 1)
	b.indexed = time.Now().Add(-31 * time.Second)
	if items := b.history(false); len(items) != 2 || items[1].Title != "First conversation" {
		t.Fatalf("%+v", items)
	}
	if w := do("POST", "sources", "http://localhost", `{"chatgpt":"","claude_web":""}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if items := b.history(false); len(items) != 0 {
		t.Fatalf("removed source still exposed: %+v", items)
	}
	if got := loadChatExportSources(config); got != (chatExportSources{}) {
		t.Fatal(got)
	}
}

func TestExplicitClaudeFileSourceAndInvalidPath(t *testing.T) {
	config, root := t.TempDir(), t.TempDir()
	p := filepath.Join(root, "conversations.json")
	raw := `[{"uuid":"claude-export","name":"Claude history","updated_at":"2026-11-29T00:00:00Z","chat_messages":[{"sender":"human","text":"hello"},{"sender":"assistant","content":[{"type":"text","text":"hi"}]}]}]`
	if err := os.WriteFile(p, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	b := &chatBridge{config: config, ctx: t.Context()}
	if err := b.saveExportSources(chatExportSources{ClaudeWeb: p}); err != nil {
		t.Fatal(err)
	}
	rows := b.history(false)
	if len(rows) != 1 || rows[0].Host != "claude-web" || rows[0].Resumable {
		t.Fatalf("%+v", rows)
	}
	records, err := readChatRecord(rows[0])
	if err != nil || len(records) != 1 || len(records[0].Messages) != 2 || records[0].Messages[1].Text != "hi" {
		t.Fatalf("%+v %v", records, err)
	}
	other := filepath.Join(root, "account.json")
	if err := os.WriteFile(other, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"relative", other, filepath.VolumeName(root) + string(filepath.Separator), filepath.Join(root, "missing")} {
		if err := b.saveExportSources(chatExportSources{ChatGPT: bad}); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if got := loadChatExportSources(config); got.ClaudeWeb != p {
		t.Fatal("invalid save overwrote previous choice")
	}
}

func TestSplitExportIndexStoresMetadataAndOpensSelectedMember(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "export.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, item := range []struct{ name, id, text string }{
		{"exports/conversations-000.json", "one", "First message"},
		{"exports/conversations-001.json", "two", "Second message"},
	} {
		w, err := z.Create(item.name)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal([]map[string]any{{"id": item.id, "title": item.id, "current_node": "u", "mapping": map[string]any{"u": map[string]any{"message": map[string]any{"author": map[string]any{"role": "user"}, "content": map[string]any{"parts": []string{item.text}}}}}}})
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	w, _ := z.Create("account.json")
	_, _ = w.Write([]byte("unrelated data"))
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	index, err := readChatIndexFile(chatFile{path: path, host: "chatgpt"})
	if err != nil || len(index) != 2 {
		t.Fatalf("%+v %v", index, err)
	}
	for _, record := range index {
		if len(record.Messages) != 0 || record.member == "" {
			t.Fatalf("not metadata-only: %+v", record)
		}
	}
	record, err := readChatRecord(index[1].chatHistoryItem)
	if err != nil || len(record) != 1 || len(record[0].Messages) != 1 || record[0].Messages[0].Text != "Second message" {
		t.Fatalf("%+v %v", record, err)
	}
	if !historyFileAllowed(path, "chatgpt", chatHistoryFileLimit+1) {
		t.Fatal("archive containing media cannot be rejected by CLI transcript size limit")
	}
	if historyFileAllowed(filepath.Join(root, "conversations.json"), "chatgpt", chatExportDataLimit+1) {
		t.Fatal("unbounded JSON accepted")
	}
	if historyFileAllowed(filepath.Join(root, "private.json"), "chatgpt", 0) {
		t.Fatal("unrelated JSON accepted")
	}
}
