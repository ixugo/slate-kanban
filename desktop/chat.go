package desktop

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"
)

type chatBridge struct {
	metrics       *dispatchTranscripts
	core          dispatchCore
	path          string
	config        string
	roots         []chatSourceRoot
	exportSources chatExportSources
	ctx           context.Context
	mu            sync.Mutex
	items         []chatHistoryItem
	indexed       time.Time
	indexCache    map[string]chatIndexEntry
	running       bool
}

func newChatBridge(ctx context.Context, config string, core dispatchCore) *chatBridge {
	home, _ := os.UserHomeDir()
	roots := chatRoots(home, config)
	for _, host := range []string{"pi", "on-my-pi"} {
		roots = append(roots, chatSourceRoot{host, filepath.Join(config, "chat-sessions", host)})
	}
	for _, host := range []string{"chatgpt", "claude-web"} {
		_ = os.MkdirAll(filepath.Join(config, "chat-history", host), 0o700)
	}
	return &chatBridge{core: core, path: "/.slate-desktop/" + rand.Text() + "/chat", config: config, ctx: ctx, roots: roots, exportSources: loadChatExportSources(config)}
}

func (b *chatBridge) script(origin string) string {
	return fmt.Sprintf(`(() => {
		if (location.origin !== %q) return;
		window.slateDesktopChat = %q;
		window.dispatchEvent(new Event("slate-desktop-chat"));
	})()`, origin, b.path)
}

func (b *chatBridge) history(refresh bool) []chatHistoryItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	if refresh || b.indexed.IsZero() || time.Since(b.indexed) > 30*time.Second {
		taskRoots, refs := dispatchChatSources(b.config)
		if b.indexCache == nil {
			b.indexCache = make(map[string]chatIndexEntry)
		}
		b.items = cachedChatHistory(append(append(slices.Clone(b.roots), b.exportSources.roots()...), taskRoots...), b.indexCache)
		markTaskChats(b.items, refs)
		b.indexed = time.Now()
	}
	return slices.Clone(b.items)
}
func (b *chatBridge) item(id string) (chatHistoryItem, bool) {
	for _, item := range b.history(false) {
		if item.ID == id {
			return item, true
		}
	}
	return chatHistoryItem{}, false
}
func chatHostList() []availableHost {
	hosts := []availableHost{}
	for _, h := range desktopHosts {
		_, err := lookupDesktopHost(h.id)
		hosts = append(hosts, availableHost{ID: h.id, Name: h.name, Available: err == nil, Efforts: h.efforts})
	}
	hosts = append(hosts, availableHost{ID: "chatgpt", Name: "ChatGPT"}, availableHost{ID: "claude-web", Name: "Claude (web)"})
	return hosts
}
func chatPageOffset(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	return max(0, min(n, 1000000))
}

type chatTurn struct {
	Profile   dispatchProfile `json:"profile"`
	SourceID  string          `json:"source_id"`
	Directory string          `json:"directory"`
	Prompt    string          `json:"prompt"`
}
type chatTurnResult struct {
	ID       string `json:"id"`
	NativeID string `json:"native_id"`
	Reply    string `json:"reply"`
}

// chatCommand builds an ordinary read-only planning conversation, not a
// dispatch job: do not enforce a dispatch receipt, bypass approval, or
// attach an existing task worktree to a new chat.
func chatCommand(profile dispatchProfile, source *chatHistoryItem, dir, piDir, promptFile string) ([]string, error) {
	var args []string
	switch profile.Host {
	case "codex":
		args = []string{"-a", "never", "-C", dir, "-c", `sandbox_mode="read-only"`, "-c", `mcp_servers={}`, "exec"}
		if source != nil {
			args = append(args, "resume")
		}
		args = append(args, profile.modelArgs()...)
		args = append(args, "--json", "--skip-git-repo-check")
		if source != nil {
			if _, err := uuid.Parse(source.NativeID); err != nil {
				return nil, err
			}
			args = append(args, source.NativeID)
		}
		args = append(args, "-")
	case "claude":
		args = []string{"--print", "--output-format", "json", "--permission-mode", "plan", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--tools", "Read,Glob,Grep"}
		args = append(args, profile.modelArgs()...)
		if source != nil {
			if _, err := uuid.Parse(source.NativeID); err != nil {
				return nil, err
			}
			args = append(args, "--resume", source.NativeID)
		} else {
			args = append(args, "--session-id", uuid.NewV4().String())
		}
	case "pi", "on-my-pi":
		args = []string{"--print", "--mode", "json", "--tools", "read,grep,find,ls", "--no-extensions"}
		args = append(args, profile.modelArgs()...)
		if source != nil {
			args = append(args, "--session", source.path)
		} else {
			args = append(args, "--session-dir", piDir)
		}
		args = append(args, "--", "@"+promptFile, "Respond to the attached user message.")
	default:
		return nil, errHostUnavailable
	}
	return args, nil
}

func chatReply(host string, raw []byte) (id, reply string) {
	if host == "claude" {
		var row map[string]any
		if json.Unmarshal(raw, &row) == nil && row["is_error"] != true {
			return stringValue(row, "session_id"), stringValue(row, "result")
		}
		return "", ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		var row map[string]any
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		switch stringValue(row, "type") {
		case "thread.started":
			id = stringValue(row, "thread_id")
		case "item.completed":
			item := mapValue(row, "item")
			if stringValue(item, "type") == "agent_message" {
				reply = stringValue(item, "text")
			}
		case "message_end":
			msg := mapValue(row, "message")
			if stringValue(msg, "role") == "assistant" {
				reply = chatText(msg["content"])
			}
		case "agent_end":
			for _, v := range listValue(row, "messages") {
				msg, _ := v.(map[string]any)
				if stringValue(msg, "role") == "assistant" {
					if t := chatText(msg["content"]); t != "" {
						reply = t
					}
				}
			}
		}
	}
	return id, reply
}

func (b *chatBridge) run(ctx context.Context, input chatTurn) (chatTurnResult, error) {
	if strings.TrimSpace(input.Prompt) == "" || len(input.Prompt) > 256<<10 || !input.Profile.valid(ctx) || dispatchHostSpec(input.Profile.Host) == nil {
		return chatTurnResult{}, errors.New("invalid chat request")
	}
	b.mu.Lock()
	if b.running {
		b.mu.Unlock()
		return chatTurnResult{}, errors.New("another conversation is running")
	}
	b.running = true
	b.mu.Unlock()
	defer func() { b.mu.Lock(); b.running = false; b.indexed = time.Time{}; b.mu.Unlock() }()
	var source *chatHistoryItem
	dir := input.Directory
	if input.SourceID != "" {
		b.history(true) // Recheck ownership before continuing a native session.
		item, ok := b.item(input.SourceID)
		if !ok || !item.Resumable || item.Host != input.Profile.Host {
			return chatTurnResult{}, errors.New("source is not resumable with the selected tool")
		}
		source = &item
		if item.Directory != "" {
			dir = item.Directory
		}
	}
	if dir == "" {
		dir = filepath.Join(b.config, "chat-workspace")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return chatTurnResult{}, err
		}
	}
	if !filepath.IsAbs(dir) {
		return chatTurnResult{}, errors.New("invalid working directory")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return chatTurnResult{}, errors.New("working directory unavailable")
	}
	exe, err := lookupDesktopHost(input.Profile.Host)
	if err != nil {
		return chatTurnResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	stop := context.AfterFunc(b.ctx, cancel)
	defer stop()
	tmp, err := os.MkdirTemp("", "slate-chat-")
	if err != nil {
		return chatTurnResult{}, err
	}
	defer os.RemoveAll(tmp)
	promptFile := filepath.Join(tmp, "message.md")
	piDir := ""
	if input.Profile.Host == "pi" || input.Profile.Host == "on-my-pi" {
		if err = os.WriteFile(promptFile, []byte(input.Prompt), 0o600); err != nil {
			return chatTurnResult{}, err
		}
		if source == nil {
			piDir = filepath.Join(b.config, "chat-sessions", input.Profile.Host, rand.Text())
			if err = os.MkdirAll(piDir, 0o700); err != nil {
				return chatTurnResult{}, err
			}
		}
	}
	args, err := chatCommand(input.Profile, source, dir, piDir, promptFile)
	if err != nil {
		return chatTurnResult{}, err
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	configureDispatchProcess(cmd)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "PATH="+desktopHostPath(exe))
	cmd.Stdin = strings.NewReader(input.Prompt)
	cmd.WaitDelay = 5 * time.Second
	out, stderr := newDispatchOutput(), newDispatchOutput()
	cmd.Stdout = out
	cmd.Stderr = stderr
	if err = cmd.Run(); err != nil {
		return chatTurnResult{}, fmt.Errorf("the selected tool did not complete: %w", err)
	}
	id, reply := chatReply(input.Profile.Host, out.Bytes())
	if id == "" && input.Profile.Host == "codex" {
		id = codexThreadID(out.first.String())
	}
	if source != nil && id == "" {
		id = source.NativeID
	}
	if piDir != "" {
		items := discoverChatHistory([]chatSourceRoot{{input.Profile.Host, piDir}})
		if len(items) > 0 {
			id = items[0].NativeID
		}
	}
	if reply == "" {
		return chatTurnResult{}, errors.New("the tool returned no assistant message")
	}
	if id == "" {
		return chatTurnResult{}, errors.New("the tool did not return a session ID")
	}
	if source != nil && source.NativeID != id {
		return chatTurnResult{}, errors.New("the tool returned a different session ID")
	}
	return chatTurnResult{ID: chatID(input.Profile.Host, "", id), NativeID: id, Reply: reply}, nil
}

func (b *chatBridge) wrap(origin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != b.path {
			next.ServeHTTP(w, r)
			return
		}
		// Local data must never be served by the shared kanban API.
		if !desktopLocalPeer(r) || r.Header.Get("X-Slate-Desktop") != "chat" ||
			(r.Header.Get("Origin") != "" && r.Header.Get("Origin") != origin) ||
			(r.Method != http.MethodGet && r.Header.Get("Origin") != origin) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		switch r.Method {
		case http.MethodGet:
			switch q.Get("action") {
			case "metrics":
				if b.metrics == nil {
					writeDispatchJSON(w, []dispatchMetric{})
					return
				}
				writeDispatchJSON(w, b.metrics.metricsSnapshot())
			case "hosts":
				writeDispatchJSON(w, chatHostList())
			case "sources":
				writeDispatchJSON(w, b.sourceSettings())
			case "models":
				if dispatchHostSpec(q.Get("host")) == nil {
					http.Error(w, "Unknown tool", 400)
					return
				}
				writeDispatchJSON(w, listDispatchModels(r.Context(), q.Get("host")))
			case "history":
				items := b.history(q.Get("refresh") == "1")
				host, search := q.Get("host"), strings.ToLower(strings.TrimSpace(q.Get("search")))
				directory := q.Get("directory")
				items = slices.DeleteFunc(items, func(i chatHistoryItem) bool {
					return (host != "" && i.Host != host) || (directory != "" && filepath.Clean(i.Directory) != filepath.Clean(directory)) || (search != "" && !strings.Contains(strings.ToLower(i.Title+" "+i.Directory), search))
				})
				offset := min(chatPageOffset(r), len(items))
				end := min(offset+50, len(items))
				writeDispatchJSON(w, map[string]any{"items": items[offset:end], "more": end < len(items)})
			case "task_sessions":
				boardID, _ := strconv.ParseInt(q.Get("board_id"), 10, 64)
				cardID, _ := strconv.ParseInt(q.Get("card_id"), 10, 64)
				if b.core == nil || boardID <= 0 || cardID <= 0 {
					http.Error(w, "Invalid task", 400)
					return
				}
				card, err := b.core.GetCardDetail(r.Context(), cardID)
				if err != nil || card.BoardID != boardID {
					http.NotFound(w, r)
					return
				}
				board, err := b.core.BoardSnapshot(r.Context(), boardID)
				if err != nil {
					http.NotFound(w, r)
					return
				}
				key, err := keyForBranch(strings.ToLower(card.Key))
				if err != nil {
					http.NotFound(w, r)
					return
				}
				hash := sha256.Sum256([]byte(filepath.Clean(board.ProjectPath)))
				project := fmt.Sprintf("%x", hash[:8])
				items := slices.DeleteFunc(b.history(false), func(item chatHistoryItem) bool { return item.taskProject != project || item.TaskKey != key })
				writeDispatchJSON(w, items)
			case "messages":
				item, ok := b.item(q.Get("id"))
				if !ok {
					http.NotFound(w, r)
					return
				}
				records, err := readChatRecord(item)
				if err != nil {
					http.Error(w, "Could not read history", 404)
					return
				}
				for _, record := range records {
					if record.ID != item.ID {
						continue
					}
					// Newest page first; clients request earlier pages by offset.
					end := max(0, len(record.Messages)-chatPageOffset(r))
					start := max(0, end-50)
					writeDispatchJSON(w, map[string]any{"item": item, "messages": record.Messages[start:end], "more": start > 0})
					return
				}
				http.NotFound(w, r)
			default:
				http.NotFound(w, r)
			}
		case http.MethodPost:
			if q.Get("action") == "sources" {
				var sources chatExportSources
				dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
				dec.DisallowUnknownFields()
				if dec.Decode(&sources) != nil {
					http.Error(w, "Invalid history source settings", 400)
					return
				}
				if err := b.saveExportSources(sources); err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				writeDispatchJSON(w, b.sourceSettings())
				return
			}
			var input chatTurn
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
			dec.DisallowUnknownFields()
			if dec.Decode(&input) != nil {
				http.Error(w, "Invalid conversation request", 400)
				return
			}
			result, err := b.run(r.Context(), input)
			if err != nil {
				http.Error(w, err.Error(), 422)
				return
			}
			writeDispatchJSON(w, result)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}
