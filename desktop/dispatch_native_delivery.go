package desktop

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"uuid"
)

// The observer belongs to exactly one CLI invocation whose stdin (or file)
// contains the prepared task message. Init/exit/old local thread-id alone
// cannot acknowledge it. Only actual native response events and the matching
// host-issued ID authorize moving the *sent* context cursor.
type dispatchNativeDelivery struct {
	mu                     sync.Mutex
	host, expected, native string
	response, mismatch     bool
	pending                []byte
	drop                   bool
}

func (o *dispatchNativeDelivery) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		line, rest, found := bytes.Cut(p, []byte("\n"))
		if !o.drop && len(o.pending)+len(line) <= 1<<20 {
			o.pending = append(o.pending, line...)
		} else {
			o.drop = true
		}
		if !found {
			break
		}
		o.flush()
		p = rest
	}
	return n, nil
}
func (o *dispatchNativeDelivery) bind(id string) {
	if _, err := uuid.Parse(id); err != nil || o.expected != "" && id != o.expected || o.native != "" && id != o.native {
		o.mismatch = true
		return
	}
	o.native = id
}
func (o *dispatchNativeDelivery) flush() {
	defer func() { o.pending = nil; o.drop = false }()
	if o.drop {
		return
	}
	var e struct {
		Type    string  `json:"type"`
		Subtype string  `json:"subtype"`
		Session string  `json:"session_id"`
		Thread  string  `json:"thread_id"`
		IsError bool    `json:"is_error"`
		Result  *string `json:"result"`
		Message struct {
			Role string `json:"role"`
		} `json:"message"`
		Item struct {
			Type string `json:"type"`
		} `json:"item"`
	}
	if json.Unmarshal(o.pending, &e) != nil {
		return
	}
	switch o.host {
	case "claude":
		if e.Type == "system" && e.Subtype == "init" && e.Session != "" {
			o.bind(e.Session)
		}
		if e.Type == "assistant" && e.Message.Role == "assistant" && e.Session != "" {
			o.bind(e.Session)
			o.response = true
		}
		if e.Type == "result" && e.Session != "" {
			o.bind(e.Session)
			if !e.IsError && e.Result != nil && *e.Result != "" {
				o.response = true
			}
		}
	case "codex":
		if e.Type == "thread.started" {
			o.bind(e.Thread)
		}
		if o.native != "" && (e.Type == "turn.completed" || e.Type == "item.completed" && (e.Item.Type == "agent_message" || e.Item.Type == "reasoning" || e.Item.Type == "mcp_tool_call" || e.Item.Type == "command_execution")) {
			o.response = true
		}
	}
}
func (o *dispatchNativeDelivery) confirmed() string {
	if o == nil {
		return ""
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.pending) > 0 || o.drop {
		o.flush()
	}
	if o.mismatch || !o.response {
		return ""
	}
	return o.native
}

type piDeliveryCursor struct {
	file   string
	id     string
	info   os.FileInfo
	offset int64
}

// Pi's --continue selects a directory, not an explicit UUID. Only a single
// regular native JSONL with a valid session header is a trustworthy identity.
func singlePiConversation(dir string) (piDeliveryCursor, bool) {
	folder := filepath.Join(dir, "conversations")
	folderInfo, err := os.Lstat(folder)
	if err != nil || !folderInfo.IsDir() {
		return piDeliveryCursor{}, false
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 1 {
		return piDeliveryCursor{}, false
	}
	entry := entries[0]
	if filepath.Ext(entry.Name()) != ".jsonl" {
		return piDeliveryCursor{}, false
	}
	file := filepath.Join(dir, "conversations", entry.Name())
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return piDeliveryCursor{}, false
	}
	f, err := os.Open(file)
	if err != nil {
		return piDeliveryCursor{}, false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return piDeliveryCursor{}, false
	}
	scanner := bufio.NewScanner(io.NewSectionReader(f, 0, 1<<20))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	if !scanner.Scan() {
		return piDeliveryCursor{}, false
	}
	var header struct{ Type, ID string }
	if json.Unmarshal(scanner.Bytes(), &header) != nil || header.Type != "session" {
		return piDeliveryCursor{}, false
	}
	if _, err := uuid.Parse(header.ID); err != nil {
		return piDeliveryCursor{}, false
	}
	if info.Size() == 0 {
		return piDeliveryCursor{}, false
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], info.Size()-1); err != nil || last[0] != '\n' {
		return piDeliveryCursor{}, false
	}
	return piDeliveryCursor{file: file, id: header.ID, info: info, offset: info.Size()}, true
}
func beginPiDelivery(dir string) (piDeliveryCursor, bool) {
	folder := filepath.Join(dir, "conversations")
	info, err := os.Lstat(folder)
	if os.IsNotExist(err) {
		return piDeliveryCursor{}, true
	}
	if err != nil || !info.IsDir() {
		return piDeliveryCursor{}, false
	}
	entries, err := os.ReadDir(folder)
	if err == nil && len(entries) == 0 {
		return piDeliveryCursor{}, true
	}
	return singlePiConversation(dir)
}
func (c piDeliveryCursor) complete(dir, promptFile, prompt string) string {
	next, ok := singlePiConversation(dir)
	if !ok || c.info != nil && (next.id != c.id || next.file != c.file || !os.SameFile(c.info, next.info)) || next.offset <= c.offset || next.offset-c.offset > 64<<20 {
		return ""
	}
	f, err := os.Open(next.file)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, next.info) {
		return ""
	}
	// Match the actual newly attached message, not old history, filenames,
	// prose or a directory mtime. Never persist or log transcript content.
	expected := "<file name=" + strings.TrimSpace(string(mustJSON(promptFile))) + ">\n" + prompt + "\n</file>\nFollow the attached task instructions."
	scan := bufio.NewScanner(io.NewSectionReader(f, c.offset, next.offset-c.offset))
	scan.Buffer(make([]byte, 64<<10), 8<<20)
	sent, responded := false, false
	for scan.Scan() {
		var row struct {
			Type    string `json:"type"`
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scan.Bytes(), &row) != nil {
			return ""
		}
		if row.Type != "message" {
			continue
		}
		if row.Message.Role == "user" {
			var parts []struct{ Type, Text string }
			if json.Unmarshal(row.Message.Content, &parts) == nil {
				for _, p := range parts {
					if p.Type == "text" && p.Text == expected {
						sent = true
					}
				}
			}
		}
		if row.Message.Role == "assistant" && sent {
			responded = true
		}
	}
	if scan.Err() != nil || !sent || !responded {
		return ""
	}
	return next.id
}
func mustJSON(s string) []byte { b, _ := json.Marshal(s); return b }

// A previous Pi anchor must still name the exact session file and its
// acknowledged append boundary. Recreated/truncated/replaced unknown
// transcripts cannot masquerade as the previously delivered history.
func (c piDeliveryCursor) boundaryDigest(offset int64) string {
	if offset <= 0 || offset > c.offset {
		return ""
	}
	f, err := os.Open(c.file)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, c.info) {
		return ""
	}
	start := max(int64(0), offset-4096)
	b := make([]byte, offset-start)
	if _, err = f.ReadAt(b, start); err != nil {
		return ""
	}
	return promptHash(string(b))
}
