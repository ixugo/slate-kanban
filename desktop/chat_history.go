package desktop

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Chat history is read locally, without reading authentication files. A public
// board never receives raw conversation history or filesystem paths.
const (
	chatHistoryFileLimit = 64 << 20
	chatHistoryFileCount = 5000
	chatMessageLimit     = 10000
)

type chatMessage struct {
	Sequence uint64 `json:"sequence,omitempty"`
	Failed   bool   `json:"failed,omitempty"`
	CallID   string `json:"call_id,omitempty"`
	Tool     string `json:"tool,omitempty"`
	Exit     *int   `json:"exit_code,omitempty"`
	Role     string `json:"role"`
	Text     string `json:"text"`
}

type chatHistoryItem struct {
	ID          string    `json:"id"`
	Host        string    `json:"host"`
	NativeID    string    `json:"native_id"`
	Title       string    `json:"title"`
	Directory   string    `json:"directory,omitempty"`
	Updated     time.Time `json:"updated"`
	Resumable   bool      `json:"resumable"`
	TaskKey     string    `json:"task_key,omitempty"`
	TaskPhase   string    `json:"task_phase,omitempty"`
	taskProject string
	path        string
}

type chatHistoryRecord struct {
	chatHistoryItem
	Messages []chatMessage `json:"messages"`
	Usage    *chatUsage    `json:"usage,omitempty"`
}

type chatSourceRoot struct {
	host string
	path string
}

func chatRoots(home, _ string) []chatSourceRoot {
	envDir := func(env, fallback string) string {
		if value := os.Getenv(env); value != "" && filepath.IsAbs(value) {
			return value
		}
		return filepath.Join(home, fallback)
	}
	return []chatSourceRoot{
		{"codex", filepath.Join(envDir("CODEX_HOME", ".codex"), "sessions")},
		{"claude", filepath.Join(envDir("CLAUDE_CONFIG_DIR", ".claude"), "projects")},
		{"pi", filepath.Join(envDir("PI_CODING_AGENT_DIR", ".pi/agent"), "sessions")},
		{"on-my-pi", filepath.Join(home, ".omp", "agent", "sessions")},
		{"on-my-pi", filepath.Join(home, ".oh-my-pi", "agent", "sessions")},
	}
}

func chatID(host, path, nativeID string) string {
	if nativeID != "" {
		path = ""
	}
	sum := sha256.Sum256([]byte(host + "\x00" + path + "\x00" + nativeID))
	return fmt.Sprintf("%x", sum[:16])
}

func stringValue(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}
func mapValue(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}
func listValue(m map[string]any, key string) []any {
	v, _ := m[key].([]any)
	return v
}
func chatText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var parts []string
		for _, p := range x {
			if text := chatText(p); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		switch stringValue(x, "type") {
		case "text", "input_text", "output_text", "":
			if text := stringValue(x, "text"); text != "" {
				return text
			}
			return chatText(x["parts"])
		}
	}
	return ""
}
func clipChatText(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
func (c *chatHistoryRecord) add(role, text string) {
	if role == "human" {
		role = "user"
	}
	if role == "thinking" {
		text = ""
	} else if role != "user" && role != "assistant" && role != "tool" && role != "progress" {
		return
	}
	if role == "user" {
		text, _, _ = strings.Cut(text, chatContextMarker)
		text = strings.ReplaceAll(text, chatGuidanceMarker, "\n\n")
	}
	if role == "assistant" && strings.Contains(text, "```slate-task") {
		prose, payload := splitChatTaskReply(text)
		if requests, err := decodeChatTasks(payload); err == nil && requests[0].Turn != "" {
			text = prose
		}
	}
	if role != "thinking" && strings.TrimSpace(text) == "" {
		return
	}
	if c.Title == "" && role == "user" {
		c.Title = clipChatText(strings.Join(strings.Fields(text), " "), 100)
	}
	if len(c.Messages) < chatMessageLimit {
		c.Messages = append(c.Messages, chatMessage{Role: role, Text: text})
	}
}
func (c *chatHistoryRecord) finish() {
	c.ID = chatID(c.Host, c.path, c.NativeID)
	if c.Title == "" {
		c.Title = c.NativeID
	}
	if c.Title == "" {
		c.Title = filepath.Base(c.path)
	}
	c.Resumable = c.NativeID != "" && (c.Host == "codex" || c.Host == "claude" || c.Host == "pi" || c.Host == "on-my-pi")
}

// Codex records AGENTS.md and runtime instructions as role=user response items;
// these are context, not the user's request or conversation title.
func codexContextMessage(text string) bool {
	text = strings.TrimSpace(text)
	first, _, _ := strings.Cut(text, "\n")
	if strings.TrimSpace(first) == "# AGENTS.md" || strings.HasPrefix(first, "# AGENTS.md instructions for ") {
		return true
	}
	for _, prefix := range []string{"<environment_context>", "<permissions instructions>", "<collaboration_mode>", "<user_instructions>", "<system-reminder>"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

// Include visible tool output in the transcript, never in the session index.
// Keep private reasoning and system messages out of chat.
func nativeToolText(host, typ string, row map[string]any) string {
	var parts []string
	switch host {
	case "codex":
		if typ != "response_item" {
			return ""
		}
		payload := mapValue(row, "payload")
		switch stringValue(payload, "type") {
		case "function_call_output", "custom_tool_call_output":
			return chatText(payload["output"])
		case "function_call", "custom_tool_call":
			name := stringValue(payload, "name")
			if strings.HasPrefix(name, "mcp__") {
				return name
			}
			var args map[string]any
			if json.Unmarshal([]byte(stringValue(payload, "arguments")), &args) == nil {
				return toolInputText(args)
			}
		}
	case "claude", "pi", "on-my-pi":
		msg := mapValue(row, "message")
		if stringValue(msg, "role") == "toolResult" {
			return chatText(msg["content"])
		}
		for _, part := range listValue(msg, "content") {
			block, _ := part.(map[string]any)
			switch stringValue(block, "type") {
			case "tool_result":
				parts = append(parts, chatText(block["content"]))
			case "tool_use":
				parts = append(parts, toolInputText(mapValue(block, "input")))
			case "toolCall":
				parts = append(parts, toolInputText(mapValue(block, "arguments")))
			}
		}
	}
	return strings.Join(parts, "\n")
}

func parseNativeChat(path, host string, reader io.Reader, updated time.Time) (chatHistoryRecord, error) {
	return readNativeChat(path, host, reader, updated, false)
}
func readNativeChat(path, host string, reader io.Reader, updated time.Time, indexOnly bool) (chatHistoryRecord, error) {
	c := chatHistoryRecord{chatHistoryItem: chatHistoryItem{Host: host, path: path, Updated: updated}, Messages: []chatMessage{}}
	type branchEntry struct{ parent, role, text string }
	branches := map[string]branchEntry{}
	leaf := ""
	linkedMessages := 0
	explicitTitle := ""
	codexUserTitle := ""
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	for scanner.Scan() {
		var row map[string]any
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			continue
		}
		if row["isSidechain"] == true {
			continue
		}
		if !indexOnly {
			if usage := chatHistoryUsage(host, row); usage != nil {
				c.Usage = usage
			}
		}
		typ := stringValue(row, "type")
		payload := mapValue(row, "payload")
		var role, text, entryID, parentID string
		switch host {
		case "codex":
			if typ == "session_meta" {
				c.NativeID = stringValue(payload, "id")
				c.Directory = stringValue(payload, "cwd")
				for _, key := range []string{"thread_name", "title", "name"} {
					if title := strings.TrimSpace(stringValue(payload, key)); title != "" && !codexContextMessage(title) {
						explicitTitle = clipChatText(title, 100)
						break
					}
				}
			}
			if typ == "event_msg" && stringValue(payload, "type") == "user_message" && codexUserTitle == "" {
				if msg := strings.TrimSpace(stringValue(payload, "message")); msg != "" && !codexContextMessage(msg) {
					msg, _, _ = strings.Cut(msg, chatContextMarker)
					codexUserTitle = clipChatText(strings.Join(strings.Fields(msg), " "), 100)
				}
			}
			if !indexOnly && typ == "response_item" && stringValue(payload, "type") == "reasoning" {
				role = "thinking"
			}
			if typ == "response_item" && stringValue(payload, "type") == "message" {
				role, text = stringValue(payload, "role"), chatText(payload["content"])
				if role == "assistant" && stringValue(payload, "phase") == "commentary" {
					role = "progress"
				}
				if role == "user" && codexContextMessage(text) {
					role, text = "", ""
				}
			}
		case "claude":
			entryID, parentID = stringValue(row, "uuid"), stringValue(row, "parentUuid")
			if c.NativeID == "" {
				c.NativeID = stringValue(row, "sessionId")
				c.Directory = stringValue(row, "cwd")
			}
			if typ == "user" || typ == "assistant" {
				msg := mapValue(row, "message")
				role, text = stringValue(msg, "role"), chatText(msg["content"])
			}
		case "pi", "on-my-pi":
			entryID, parentID = stringValue(row, "id"), stringValue(row, "parentId")
			if typ == "session" {
				c.NativeID = stringValue(row, "id")
				c.Directory = stringValue(row, "cwd")
			}
			if typ == "message" {
				msg := mapValue(row, "message")
				role, text = stringValue(msg, "role"), chatText(msg["content"])
			}
			if typ == "session_info" && stringValue(row, "name") != "" {
				explicitTitle = clipChatText(stringValue(row, "name"), 100)
				c.Title = explicitTitle
			}
		}
		if !indexOnly {
			if output := nativeToolText(host, typ, row); output != "" {
				if text == "" || role == "toolResult" {
					role, text = "tool", output
				} else {
					text += "\n\n" + output
				}
			}
		}
		before := len(c.Messages)
		c.add(role, text)
		if host == "codex" && role == "tool" && len(c.Messages) > before {
			event := &c.Messages[before]
			event.CallID = stringValue(payload, "call_id")
			if kind := stringValue(payload, "type"); kind == "function_call" || kind == "custom_tool_call" {
				event.Tool = stringValue(payload, "name")
			}
		}
		if !indexOnly && entryID != "" && (parentID != "" || role == "user" || role == "assistant") {
			branches[entryID] = branchEntry{parentID, role, text}
			leaf = entryID
			if role == "user" || role == "assistant" {
				linkedMessages++
			}
		}
		if indexOnly && c.NativeID != "" && len(c.Messages) > 0 {
			if host != "codex" && c.Title != "" || host == "codex" && (explicitTitle != "" || codexUserTitle != "" || c.Title != "" && role == "assistant") {
				break
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return c, err
	}
	if !indexOnly && (host == "pi" || host == "on-my-pi" || host == "claude") && linkedMessages > 0 && leaf != "" {
		var chain []branchEntry
		seen := map[string]bool{}
		for node := leaf; node != "" && !seen[node]; {
			seen[node] = true
			entry, ok := branches[node]
			if !ok {
				break
			}
			chain = append(chain, entry)
			node = entry.parent
		}
		c.Messages = []chatMessage{}
		c.Title = explicitTitle
		for i := len(chain) - 1; i >= 0; i-- {
			c.add(chain[i].role, chain[i].text)
		}
	}
	if host == "codex" {
		if explicitTitle != "" {
			c.Title = explicitTitle
		} else if codexUserTitle != "" {
			c.Title = codexUserTitle
		}
	}
	c.finish()
	return c, nil
}

func historyFileAllowed(path, host string, size int64) bool {
	return dispatchHostSpec(host) != nil && filepath.Ext(path) == ".jsonl" && size <= chatHistoryFileLimit
}

func readChatRecord(item chatHistoryItem) ([]chatHistoryRecord, error) {
	info, err := os.Lstat(item.path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !historyFileAllowed(item.path, item.Host, info.Size()) {
		return nil, fmt.Errorf("unsupported history file")
	}
	file, err := os.Open(item.path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	c, err := parseNativeChat(item.path, item.Host, io.LimitReader(file, chatHistoryFileLimit), info.ModTime())
	if err != nil {
		return nil, err
	}
	if c.NativeID == "" || len(c.Messages) == 0 {
		return nil, nil
	}
	return []chatHistoryRecord{c}, nil
}

type chatFile struct {
	path, host string
	updated    time.Time
	size       int64
}

type chatIndexEntry struct {
	file  chatFile
	items []chatHistoryItem
}

func discoverChatHistory(roots []chatSourceRoot) []chatHistoryItem {
	return cachedChatHistory(roots, make(map[string]chatIndexEntry))
}

// The native Codex session index keeps generated and renamed conversation
// titles independently of rollouts. Read only this known metadata file.
func codexSessionTitles(roots []chatSourceRoot) map[string]string {
	titles := map[string]string{}
	seen := map[string]bool{}
	for _, root := range roots {
		if root.host != "codex" || !filepath.IsAbs(root.path) {
			continue
		}
		base := filepath.Base(root.path)
		if base != "sessions" && base != "archived_sessions" {
			continue
		}
		path := filepath.Join(filepath.Dir(root.path), "session_index.jsonl")
		if seen[path] {
			continue
		}
		seen[path] = true
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
			continue
		}
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(io.LimitReader(file, 32<<20))
		scanner.Buffer(make([]byte, 4096), 1<<20)
		for scanner.Scan() {
			var row struct {
				ID         string `json:"id"`
				ThreadName string `json:"thread_name"`
			}
			if json.Unmarshal(scanner.Bytes(), &row) == nil && row.ID != "" && strings.TrimSpace(row.ThreadName) != "" && !codexContextMessage(row.ThreadName) {
				titles[row.ID] = clipChatText(strings.TrimSpace(row.ThreadName), 100)
			}
		}
		_ = file.Close()
	}
	return titles
}

func cachedChatHistory(roots []chatSourceRoot, cache map[string]chatIndexEntry) []chatHistoryItem {
	var files []chatFile
	titles := codexSessionTitles(roots)
	for _, root := range roots {
		if dispatchHostSpec(root.host) == nil || !filepath.IsAbs(root.path) ||
			(root.host == "codex" && filepath.Base(root.path) == "archived_sessions") {
			continue
		}
		_ = filepath.WalkDir(root.path, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "subagents" || d.Name() == "tool-results" {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if filepath.Ext(path) != ".jsonl" {
				return nil
			}
			info, err := d.Info()
			if err == nil && historyFileAllowed(path, root.host, info.Size()) {
				files = append(files, chatFile{path, root.host, info.ModTime(), info.Size()})
			}
			return nil
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].updated.After(files[j].updated) })
	if len(files) > chatHistoryFileCount {
		files = files[:chatHistoryFileCount]
	}
	items := []chatHistoryItem{}
	seen := map[string]int{}
	visited := map[string]bool{}
	for _, f := range files {
		key := f.host + "\x00" + f.path
		visited[key] = true
		entry, ok := cache[key]
		if !ok || entry.file.size != f.size || !entry.file.updated.Equal(f.updated) {
			records, err := readChatIndexFile(f)
			if err != nil {
				continue
			}
			entry = chatIndexEntry{file: f, items: []chatHistoryItem{}}
			for _, r := range records {
				entry.items = append(entry.items, r.chatHistoryItem)
			}
			cache[key] = entry
		}
		for _, item := range entry.items {
			if item.Host == "codex" && titles[item.NativeID] != "" {
				item.Title = titles[item.NativeID]
			}
			if index, ok := seen[item.ID]; !ok {
				seen[item.ID] = len(items)
				items = append(items, item)
			} else if item.Updated.After(items[index].Updated) {
				items[index] = item
			}
		}
	}
	for key := range cache {
		if !visited[key] {
			delete(cache, key)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Updated.After(items[j].Updated) })

	return hideArchivedCodexChats(roots, items)
}

// Dispatch conversations retain their task ownership. They are inspectable from
// chat, but must not be resumed as ordinary writable sessions while a worker
// may later use them. The UI offers an explicit new-session handoff instead.
type taskChatRef struct{ project, key, phase string }

func dispatchChatSources(config string) ([]chatSourceRoot, map[string]taskChatRef) {
	root := filepath.Join(config, "desktop-dispatch-sessions")
	refs := map[string]taskChatRef{}
	var roots []chatSourceRoot
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		parts := strings.Split(rel, string(filepath.Separator))
		if len(parts) != 5 {
			return nil
		}
		host, phase := parts[3], parts[2]
		if phase != "development" && phase != "review" || dispatchHostSpec(host) == nil {
			return nil
		}
		ref := taskChatRef{parts[0], parts[1], phase}
		if parts[4] == "thread-id" && d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil || info.Size() > 100 {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err == nil && len(raw) < 100 {
				refs[host+"/"+strings.TrimSpace(string(raw))] = ref
			}
		}
		if parts[4] == "conversations" && d.IsDir() && (host == "pi" || host == "on-my-pi") {
			roots = append(roots, chatSourceRoot{host, path})
			refs[path] = ref
			return filepath.SkipDir
		}
		return nil
	})
	return roots, refs
}
func markTaskChats(items []chatHistoryItem, refs map[string]taskChatRef) {
	for i := range items {
		item := &items[i]
		ref, ok := refs[item.Host+"/"+item.NativeID]
		if !ok {
			for parent := filepath.Dir(item.path); parent != "." && parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
				if ref, ok = refs[parent]; ok {
					break
				}
			}
		}
		if ok {
			item.TaskKey = ref.key
			item.TaskPhase = ref.phase
			item.taskProject = ref.project
			item.Resumable = false
		}
	}
}

func readChatIndexFile(f chatFile) ([]chatHistoryRecord, error) {
	info, err := os.Lstat(f.path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("unsupported history file")
	}
	file, err := os.Open(f.path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	record, err := readNativeChat(f.path, f.host, io.LimitReader(file, 4<<20), f.updated, true)
	if err != nil {
		return nil, err
	}
	if record.NativeID == "" || len(record.Messages) == 0 {
		return nil, nil
	}
	return []chatHistoryRecord{record}, nil
}
