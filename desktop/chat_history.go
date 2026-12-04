package desktop

import (
	"archive/zip"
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
	chatHistoryFileLimit         = 64 << 20
	chatExportDataLimit          = 256 << 20
	chatExportArchiveLimit int64 = 8 << 30
	chatHistoryFileCount         = 5000
	chatMessageLimit             = 10000
)

type chatMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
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
	member      string
}

type chatHistoryRecord struct {
	chatHistoryItem
	Messages []chatMessage `json:"messages"`
}

type chatSourceRoot struct {
	host string
	path string
}

func chatRoots(home, config string) []chatSourceRoot {
	envDir := func(env, fallback string) string {
		if value := os.Getenv(env); value != "" && filepath.IsAbs(value) {
			return value
		}
		return filepath.Join(home, fallback)
	}
	return []chatSourceRoot{
		{"codex", filepath.Join(envDir("CODEX_HOME", ".codex"), "sessions")},
		{"codex", filepath.Join(envDir("CODEX_HOME", ".codex"), "archived_sessions")},
		{"claude", filepath.Join(envDir("CLAUDE_CONFIG_DIR", ".claude"), "projects")},
		{"pi", filepath.Join(envDir("PI_CODING_AGENT_DIR", ".pi/agent"), "sessions")},
		{"on-my-pi", filepath.Join(home, ".omp", "agent", "sessions")},
		{"on-my-pi", filepath.Join(home, ".oh-my-pi", "agent", "sessions")},
		// Official export files placed here by the user are picked up automatically.
		// Never inspect login cookies, browser storage, or private network APIs.
		{"chatgpt", filepath.Join(config, "chat-history", "chatgpt")},
		{"chatgpt", os.Getenv("SLATE_CHATGPT_HISTORY_DIR")},
		{"claude-web", filepath.Join(config, "chat-history", "claude-web")},
		{"claude-web", os.Getenv("SLATE_CLAUDE_HISTORY_DIR")},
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
	if role != "user" && role != "assistant" || strings.TrimSpace(text) == "" {
		return
	}
	if c.Title == "" && role == "user" {
		c.Title = clipChatText(strings.Join(strings.Fields(text), " "), 100)
	}
	if len(c.Messages) < chatMessageLimit {
		c.Messages = append(c.Messages, chatMessage{Role: role, Text: clipChatText(text, 40000)})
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

// Native formats differ. Only human/assistant text is exposed: tool output,
// hidden reasoning and system messages are deliberately not copied.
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
		typ := stringValue(row, "type")
		payload := mapValue(row, "payload")
		var role, text, entryID, parentID string
		switch host {
		case "codex":
			if typ == "session_meta" {
				c.NativeID = stringValue(payload, "id")
				c.Directory = stringValue(payload, "cwd")
			}
			if typ == "response_item" && stringValue(payload, "type") == "message" {
				role, text = stringValue(payload, "role"), chatText(payload["content"])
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
		c.add(role, text)
		if !indexOnly && entryID != "" && (parentID != "" || role == "user" || role == "assistant") {
			branches[entryID] = branchEntry{parentID, role, clipChatText(text, 40000)}
			leaf = entryID
			if role == "user" || role == "assistant" {
				linkedMessages++
			}
		}
		if indexOnly && c.NativeID != "" && c.Title != "" && len(c.Messages) > 0 {
			break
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
	c.finish()
	return c, nil
}

func parseExportChats(path, host string, reader io.Reader, updated time.Time) ([]chatHistoryRecord, error) {
	return scanExportChats(path, host, reader, updated, "", false)
}

// Decode one conversation at a time instead of materializing the entire account
// export. Indexing retains only metadata; opening a conversation retains only
// the requested record.
func scanExportChats(path, host string, reader io.Reader, updated time.Time, target string, indexOnly bool) ([]chatHistoryRecord, error) {
	decoder := json.NewDecoder(reader)
	start, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if start != json.Delim('[') {
		return nil, fmt.Errorf("invalid conversation export")
	}
	result := []chatHistoryRecord{}
	for decoder.More() {
		var row map[string]any
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		nativeID := stringValue(row, "uuid")
		if host == "chatgpt" {
			nativeID = stringValue(row, "id")
			if nativeID == "" {
				nativeID = stringValue(row, "conversation_id")
			}
		}
		if nativeID == "" || (target != "" && chatID(host, path, nativeID) != target) {
			continue
		}
		c := chatHistoryRecord{chatHistoryItem: chatHistoryItem{Host: host, path: path, NativeID: nativeID, Updated: updated}, Messages: []chatMessage{}}
		if host == "chatgpt" {
			c.Title = stringValue(row, "title")
			if at, ok := row["update_time"].(float64); ok && at > 0 {
				c.Updated = time.Unix(int64(at), 0)
			}
			mapping := mapValue(row, "mapping")
			// Only the selected branch, not all alternative responses.
			var chain []map[string]any
			seen := map[string]bool{}
			for node := stringValue(row, "current_node"); node != "" && !seen[node] && len(chain) < chatMessageLimit; {
				seen[node] = true
				part := mapValue(mapping, node)
				chain = append(chain, mapValue(part, "message"))
				node = stringValue(part, "parent")
			}
			for i := len(chain) - 1; i >= 0; i-- {
				msg := chain[i]
				c.add(stringValue(mapValue(msg, "author"), "role"), chatText(msg["content"]))
				if indexOnly && c.Title != "" && len(c.Messages) > 0 {
					break
				}
			}
		} else {
			c.Title = stringValue(row, "name")
			if at, err := time.Parse(time.RFC3339, stringValue(row, "updated_at")); err == nil {
				c.Updated = at
			}
			for _, raw := range listValue(row, "chat_messages") {
				msg, _ := raw.(map[string]any)
				text := chatText(msg["content"])
				if text == "" {
					text = stringValue(msg, "text")
				}
				c.add(stringValue(msg, "sender"), text)
				if indexOnly && c.Title != "" && len(c.Messages) > 0 {
					break
				}
			}
		}
		if len(c.Messages) == 0 {
			continue
		}
		c.Title = clipChatText(c.Title, 100)
		c.finish()
		if indexOnly {
			c.Messages = nil
		}
		result = append(result, c)
		if target != "" {
			return result, nil
		}
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim(']') {
		return nil, fmt.Errorf("incomplete conversation export")
	}
	return result, nil
}

func isChatExportHost(host string) bool { return host == "chatgpt" || host == "claude-web" }
func conversationJSONPath(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return name == "conversations.json" || ((strings.HasPrefix(name, "conversations-") || strings.HasPrefix(name, "conversations_")) && strings.HasSuffix(name, ".json"))
}
func chatExportPath(path string) bool {
	return conversationJSONPath(path) || strings.EqualFold(filepath.Ext(path), ".zip")
}
func historyFileAllowed(path, host string, size int64) bool {
	if isChatExportHost(host) {
		if strings.EqualFold(filepath.Ext(path), ".zip") {
			return size <= chatExportArchiveLimit
		}
		return conversationJSONPath(path) && size <= chatExportDataLimit
	}
	return filepath.Ext(path) == ".jsonl" && size <= chatHistoryFileLimit
}

func readChatRecord(item chatHistoryItem) ([]chatHistoryRecord, error) {
	return readChatFile(item.path, item.Host, item.ID, item.member, false)
}
func readChatFile(path, host, target, member string, indexOnly bool) ([]chatHistoryRecord, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !historyFileAllowed(path, host, info.Size()) {
		return nil, fmt.Errorf("unsupported history file")
	}
	if isChatExportHost(host) && strings.EqualFold(filepath.Ext(path), ".zip") {
		return readChatExportZip(path, host, info.ModTime(), target, member, indexOnly)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if isChatExportHost(host) {
		return scanExportChats(path, host, io.LimitReader(file, chatExportDataLimit), info.ModTime(), target, indexOnly)
	}
	c, err := parseNativeChat(path, host, io.LimitReader(file, chatHistoryFileLimit), info.ModTime())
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
func cachedChatHistory(roots []chatSourceRoot, cache map[string]chatIndexEntry) []chatHistoryItem {
	var files []chatFile
	for _, root := range roots {
		if !filepath.IsAbs(root.path) {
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
			if (isChatExportHost(root.host) && !chatExportPath(path)) || (!isChatExportHost(root.host) && filepath.Ext(path) != ".jsonl") {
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

	return items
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
	if f.host == "chatgpt" || f.host == "claude-web" {
		return readChatFile(f.path, f.host, "", "", true)
	}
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

// Read only the conversation JSON members of an official export. No extraction
// occurs and no other account files (including credentials) are opened.
func readChatExportZip(path, host string, updated time.Time, target, member string, indexOnly bool) ([]chatHistoryRecord, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	result := []chatHistoryRecord{}
	var total uint64
	for _, entry := range archive.File {
		if !conversationJSONPath(entry.Name) || !entry.FileInfo().Mode().IsRegular() || (member != "" && entry.Name != member) {
			continue
		}
		if entry.UncompressedSize64 > chatExportDataLimit || total > chatExportDataLimit-entry.UncompressedSize64 {
			return nil, fmt.Errorf("history export exceeds local size limit")
		}
		total += entry.UncompressedSize64
		reader, err := entry.Open()
		if err != nil {
			return nil, err
		}
		records, err := scanExportChats(path, host, io.LimitReader(reader, chatExportDataLimit), updated, target, indexOnly)
		_ = reader.Close()
		if err != nil {
			return nil, err
		}
		for i := range records {
			records[i].member = entry.Name
		}
		result = append(result, records...)
		if target != "" && len(records) > 0 {
			break
		}
	}
	return result, nil
}
