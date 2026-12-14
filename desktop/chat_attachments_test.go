package desktop

import (
	"bytes"
	"mime/multipart"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChatAttachmentBoundary(t *testing.T) {
	for _, tc := range []struct {
		field string
		count int
		ok    bool
	}{
		{"file", 1, true}, {"file", 7, false}, {"picture", 1, true}, {"other", 1, false},
	} {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		if err := mw.WriteField("turn", `{"prompt":"inspect"}`); err != nil {
			t.Fatal(err)
		}
		for range tc.count {
			part, err := mw.CreateFormFile(tc.field, "../../outside.txt")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = part.Write([]byte("do not inline")); err != nil {
				t.Fatal(err)
			}
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/chat", &buf)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		var turn chatTurn
		dir := t.TempDir()
		err := readChatTurn(httptest.NewRecorder(), r, &turn, dir)
		if (err == nil) != tc.ok {
			t.Fatalf("%+v: %v", tc, err)
		}
		if tc.ok && (turn.Prompt != "inspect" || len(turn.files) != 1 || turn.files[0].picture != (tc.field == "picture") || turn.files[0].path != filepath.Join(dir, "attachment-1.txt") || strings.Contains(turn.fileContext(), "do not inline")) {
			t.Fatalf("unexpected turn %+v", turn)
		}
	}
}

func TestChatAttachmentCommands(t *testing.T) {
	dir := t.TempDir()
	files := []chatAttachment{{path: filepath.Join(dir, "1.png"), picture: true}, {path: filepath.Join(dir, "2.txt")}}
	for _, host := range []string{"codex", "claude", "pi", "on-my-pi"} {
		for _, src := range []*chatHistoryItem{nil, {NativeID: "12345678-1234-4234-8234-123456789abc", path: "session.jsonl"}} {
			args, err := chatCommand(dispatchProfile{Host: host, Model: "test"}, src, "project", "pi", "prompt", files...)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(args, files[1].path) || slices.Contains(args, "--image") != (host == "codex") || slices.Contains(args, files[0].path) != (host == "codex") || slices.Contains(args, dir) != (host == "claude") {
				t.Fatalf("unexpected %s command %v", host, args)
			}
		}
	}
}
