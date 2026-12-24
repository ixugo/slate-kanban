package desktop

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	"gorm.io/gorm"

	"slate-kanban/internal/core/kanban"
)

type chatEffortKey struct{ session, model string }

type chatBridge struct {
	// Only accessed by the single active run. Never replace a user-selected effort.
	recoveredEfforts map[chatEffortKey]string
	db               *gorm.DB
	metrics          *dispatchTranscripts
	createTask       chatCardCreator
	core             dispatchCore
	path             string
	config           string
	roots            []chatSourceRoot
	ctx              context.Context
	mu               sync.Mutex
	items            []chatHistoryItem
	indexed          time.Time
	indexCache       map[string]chatIndexEntry
	running          bool
	steering         *chatSteering
}

func newChatBridge(ctx context.Context, config string, core dispatchCore) *chatBridge {
	home, _ := os.UserHomeDir()
	roots := chatRoots(home, config)
	for _, host := range []string{"pi", "on-my-pi"} {
		roots = append(roots, chatSourceRoot{host, filepath.Join(config, "chat-sessions", host)})
	}

	return &chatBridge{core: core, path: "/.slate-desktop/" + rand.Text() + "/chat", config: config, ctx: ctx, roots: roots}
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
		b.items = cachedChatHistory(append(slices.Clone(b.roots), taskRoots...), b.indexCache)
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
	return hosts
}
func chatPageOffset(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	return max(0, min(n, 1000000))
}

type chatTurn struct {
	TurnID      string `json:"turn_id,omitempty"`
	emit        func(string)
	activity    func(chatMessage)
	files       []chatAttachment
	Profile     dispatchProfile `json:"profile"`
	SourceID    string          `json:"source_id"`
	Directory   string          `json:"directory"`
	Prompt      string          `json:"prompt"`
	Skills      []string        `json:"skills,omitempty"`
	TaskBoardID int64           `json:"task_board_id,omitempty"`
}
type chatTurnResult struct {
	RecoveredEffort string            `json:"recovered_effort,omitempty"`
	ID              string            `json:"id"`
	NativeID        string            `json:"native_id"`
	Reply           string            `json:"reply"`
	Usage           *chatUsage        `json:"usage,omitempty"`
	Tasks           []chatCreatedTask `json:"tasks,omitempty"`
	TaskError       string            `json:"task_error,omitempty"`
}

// chatCommand builds an ordinary read-only planning conversation, not a
// dispatch job: do not enforce a dispatch receipt, bypass approval, or
// attach an existing task worktree to a new chat.
func chatCommand(profile dispatchProfile, source *chatHistoryItem, dir, piDir, promptFile string, files ...chatAttachment) ([]string, error) {
	return chatCommandWithTask(profile, source, dir, piDir, promptFile, "", "", files...)
}

func chatCommandWithTask(profile dispatchProfile, source *chatHistoryItem, dir, piDir, promptFile, taskURL, taskExtension string, files ...chatAttachment) ([]string, error) {
	var args []string
	switch profile.Host {
	case "codex":
		if source != nil {
			if _, err := uuid.Parse(source.NativeID); err != nil {
				return nil, err
			}
		}
		args = codexChatArgs(dir, taskURL)
	case "claude":
		mode, config := "plan", `{"mcpServers":{}}`
		if taskURL != "" {
			mode = "dontAsk"
			config = fmt.Sprintf(`{"mcpServers":{"slate":{"type":"http","url":%q}}}`, taskURL)
		}
		args = []string{"--print", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--permission-mode", mode, "--strict-mcp-config", "--mcp-config", config, "--tools", "Read,Glob,Grep"}
		if taskURL != "" {
			args = append(args, "--allowedTools", "Read,Glob,Grep,mcp__slate__submit_task_batch")
		}
		if len(files) > 0 {
			args = append(args, "--add-dir", filepath.Dir(files[0].path))
		}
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
		tools := "read,grep,find,ls"
		if taskURL != "" {
			tools += ",submit_task_batch"
		}
		args = []string{"--print", "--mode", "json", "--tools", tools, "--no-extensions"}
		if taskURL != "" {
			if taskExtension == "" {
				return nil, errors.New("task tool extension unavailable")
			}
			args = append(args, "--extension", taskExtension)
		}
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

// Claude stream-json ends with the result record used for session ID and usage.
func claudeResult(raw []byte) []byte {
	raw = bytes.TrimSpace(raw)
	return raw[bytes.LastIndexByte(raw, '\n')+1:]
}

func chatReply(host string, raw []byte) (id, reply string) {
	if host == "claude" {
		var row map[string]any
		if json.Unmarshal(claudeResult(raw), &row) == nil && row["is_error"] != true {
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
			if stringValue(item, "type") == "agent_message" && stringValue(item, "phase") != "commentary" {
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

// Native CLIs may report the physical path of the working directory, while
// Slate stores its symlink spelling (notably /var versus /private/var on macOS).
// Compare directory identity, never accept a different project or arbitrary
// path merely because its string shares a prefix.
func sameChatDirectory(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	left, err := os.Stat(a)
	if err != nil || !left.IsDir() {
		return false
	}
	right, err := os.Stat(b)
	return err == nil && right.IsDir() && os.SameFile(left, right)
}

func chatWorkingDirectory(config, dir string) string {
	if dir == "" {
		return filepath.Join(config, "chat-workspace")
	}
	return dir
}

func (b *chatBridge) run(ctx context.Context, input chatTurn) (chatTurnResult, error) {
	if input.Profile.Host == "" || strings.TrimSpace(input.Profile.Model) == "" {
		return chatTurnResult{}, errors.New("choose a chat tool and model")
	}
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
	defer func() { b.mu.Lock(); b.running = false; b.steering = nil; b.indexed = time.Time{}; b.mu.Unlock() }()
	originalPrompt := input.Prompt
	var source *chatHistoryItem
	dir := input.Directory
	localContext, err := chatSkillContext(input.Skills, chatHomeDir())
	if err != nil {
		return chatTurnResult{}, err
	}
	localContext += input.fileContext()
	var taskNonce string
	var initial *kanban.Snapshot
	if input.TaskBoardID != 0 {
		if input.TaskBoardID < 0 || b.core == nil || b.createTask == nil {
			return chatTurnResult{}, errors.New("invalid task project")
		}
		board, err := b.core.BoardSnapshot(ctx, input.TaskBoardID)
		if err != nil {
			return chatTurnResult{}, err
		}
		dir = board.ProjectPath
		var taskContext string
		taskContext, taskNonce = chatTaskContext(input.TaskBoardID, board.Name, dir)
		initial = board
		localContext += taskContext + chatMoveContext(board, taskNonce)
	}
	if localContext != "" {
		input.Prompt += chatContextMarker + "Context selected in Slate for this message:" + localContext
		if len(input.Prompt) > 256<<10 {
			return chatTurnResult{}, errors.New("message and selected skills exceed the chat context limit")
		}
	}
	if input.SourceID != "" {
		b.history(true) // Recheck ownership before continuing a native session.
		item, ok := b.item(input.SourceID)
		if !ok || !item.Resumable || item.Host != input.Profile.Host {
			return chatTurnResult{}, errors.New("source is not resumable with the selected tool")
		}
		if input.TaskBoardID != 0 && item.Directory != "" && !sameChatDirectory(chatWorkingDirectory(b.config, dir), item.Directory) {
			return chatTurnResult{}, errors.New("start a new chat to create tasks for a different project")
		}
		source = &item
		if item.Directory != "" && (input.TaskBoardID == 0 || dir == item.Directory) {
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
	piRPC := input.Profile.Host == "pi" && chatPiRPCSupported(ctx, exe)
	automatic := input.Profile.Host == "codex" && input.Profile.Effort == ""
	if automatic && source != nil {
		input.Profile.Effort = b.recoveredEfforts[chatEffortKey{source.NativeID, input.Profile.Model}]
	}
	// Print-mode tools read stdin only once. Interrupt the old process and
	// reissue the amended request before any task payload can be applied.
	guidance := &chatSteering{key: input.TurnID, remaining: (256 << 10) - len(input.Prompt)}
	suffix := input.Prompt[len(originalPrompt):]
	b.mu.Lock()
	b.steering = guidance
	b.mu.Unlock()
	var taskStage *chatTaskStage
	if initial != nil {
		// Source ID has a stable length; final server-generated link is set
		// only after the CLI's native session is confirmed.
		taskStage, err = newChatTaskStage(initial, taskNonce, input.Profile.Host+"/"+strings.Repeat("0", 32))
		if err != nil {
			return chatTurnResult{}, err
		}
	}
	var stagedTasks []chatTaskRequest
	var taskProblem string
	correctingTask := false
	var out *dispatchOutput
	var detail, id, reply string
	for {
		attempt, interrupt := context.WithCancel(ctx)
		var taskEpoch uint64
		taskURL, extension := "", ""
		stopTool := func() {}
		if taskStage != nil {
			taskStage.begin()
			taskEpoch = taskStage.epoch
			taskURL, stopTool, err = serveDispatchTools(taskStage.handler(interrupt))
			if err != nil {
				interrupt()
				return chatTurnResult{}, fmt.Errorf("Slate chat task MCP channel unavailable: %w", err)
			}
			if input.Profile.Host == "pi" || input.Profile.Host == "on-my-pi" {
				extension = filepath.Join(tmp, "slate-chat-task.ts")
				if err = os.WriteFile(extension, []byte(fmt.Sprintf(chatTaskPiExtension, chatTaskBatchSchema, taskURL)), 0600); err != nil {
					stopTool()
					interrupt()
					return chatTurnResult{}, err
				}
			}
		}
		attemptFiles := input.files
		if correctingTask {
			attemptFiles = nil
		}
		args, err := chatCommandWithTask(input.Profile, source, dir, piDir, promptFile, taskURL, extension, attemptFiles...)
		if err != nil {
			stopTool()
			interrupt()
			return chatTurnResult{}, err
		}
		var nativeGuidance piChatGuidance
		if piRPC {
			args, err = piChatRPCArgs(args)
			if err != nil {
				stopTool()
				interrupt()
				return chatTurnResult{}, err
			}
		}
		b.mu.Lock()
		guidance.cancel = interrupt
		if piRPC && taskStage == nil {
			guidance.cancel = nil
			nativeGuidance = piChatGuidance{
				take: func() []string {
					b.mu.Lock()
					defer b.mu.Unlock()
					pending := guidance.pending
					guidance.pending = nil
					return pending
				},
				restore: func(pending []string) {
					b.mu.Lock()
					defer b.mu.Unlock()
					guidance.pending = append(pending, guidance.pending...)
				},
			}
		} else if len(guidance.pending) > 0 {
			interrupt()
		}
		b.mu.Unlock()
		out = newDispatchOutput()
		stderr := newDispatchOutput()
		live := chatStream{emit: input.emit, activity: input.activity}
		var stdout io.Writer = out
		if input.emit != nil {
			stdout = io.MultiWriter(out, &live)
		}
		if input.Profile.Host == "codex" {
			err = runCodexChat(attempt, exe, dir, args, source, input, attemptFiles, stdout, stderr)
		} else {
			cmd := exec.CommandContext(attempt, exe, args...)
			configureDispatchProcess(cmd)
			cmd.Dir = dir
			cmd.Env = append(cmd.Environ(), "PATH="+desktopHostPath(exe))
			cmd.Stdin = strings.NewReader(input.Prompt)
			cmd.WaitDelay = 5 * time.Second
			cmd.Stdout = stdout
			cmd.Stderr = stderr
			if piRPC {
				expectedNative := ""
				if source != nil {
					expectedNative = source.NativeID
				}
				err = runPiChatRPC(attempt, cmd, input.Prompt, expectedNative, nativeGuidance)
			} else {
				err = cmd.Run()
			}
		}
		stopTool()
		interrupt()
		b.mu.Lock()
		extra := guidance.pending
		guidance.pending = nil
		guidance.cancel = nil
		if len(extra) == 0 {
			b.steering = nil
		}
		b.mu.Unlock()
		if ctx.Err() != nil {
			return chatTurnResult{}, ctx.Err()
		}
		if taskStage != nil {
			if problem, exhausted := taskStage.exhausted(taskEpoch); exhausted {
				// This is a format rejection, not provider or user cancellation.
				// No accepted batch survives the rejection and no writes occurred.
				taskProblem = problem
				stagedTasks = nil
				live.flush()
				id, reply = chatReply(input.Profile.Host, out.Bytes())
				id = chatNativeTurnID(input.Profile.Host, id, source, piDir, out)
				if id == "" {
					return chatTurnResult{}, fmt.Errorf("%s; no task changes applied", taskProblem)
				}
				break
			}
		}
		if len(extra) > 0 {
			correctingTask = false
			originalPrompt += strings.Join(extra, "")
			input.Prompt = originalPrompt + suffix
			if piDir != "" || input.Profile.Host == "pi" || input.Profile.Host == "on-my-pi" {
				if err := os.WriteFile(promptFile, []byte(input.Prompt), 0600); err != nil {
					return chatTurnResult{}, err
				}
			}
			if source == nil {
				// Resume only a persisted session belonging to this tool and project.
				native := codexThreadID(out.first.String())
				if input.Profile.Host == "claude" {
					native = args[len(args)-1]
				}
				if piDir != "" {
					if items := discoverChatHistory([]chatSourceRoot{{input.Profile.Host, piDir}}); len(items) > 0 {
						native = items[0].NativeID
					}
				}
				if native != "" {
					for _, item := range b.history(true) {
						if item.NativeID == native && item.Host == input.Profile.Host && item.Resumable && sameChatDirectory(item.Directory, dir) {
							source = &item
							break
						}
					}
				}
			}
			continue
		}
		live.flush()
		if err == nil {
			id, reply = chatReply(input.Profile.Host, out.Bytes())
			if reply != "" || (taskStage != nil && input.Profile.Host == "codex") {
				if taskStage != nil {
					id = chatNativeTurnID(input.Profile.Host, id, source, piDir, out)
					if id == "" {
						return chatTurnResult{}, errors.New("task tool did not return a session ID; no task changes applied")
					}
					if source != nil && source.NativeID != id {
						return chatTurnResult{}, errors.New("task tool returned a different session ID; no task changes applied")
					}
					var retry bool
					stagedTasks, taskProblem, retry = taskStage.finish()
					if taskProblem != "" && retry {
						// Corrections are new prompts in the exact same native
						// conversation, never a fresh session or a replay of writes.
						resumed := chatCorrectionSession(input.Profile.Host, id, dir, piDir, source)
						if resumed == nil {
							taskProblem += "; cannot resume the original native session"
						} else {
							source = resumed
							correctingTask = true
							input.Prompt = chatContextMarker + taskStage.correctionPrompt(taskProblem)
							if input.Profile.Host == "pi" || input.Profile.Host == "on-my-pi" {
								if err = os.WriteFile(promptFile, []byte(input.Prompt), 0600); err != nil {
									return chatTurnResult{}, err
								}
							}
							b.mu.Lock()
							b.steering = guidance
							b.mu.Unlock()
							continue
						}
					} else if taskProblem != "" {
						taskProblem += "; format correction limit exhausted (3/3)"
					}
				}
				break
			}
		}
		var fallback string
		detail, fallback = chatDiagnostic(out.String(), stderr.String())
		if err == nil {
			break
		}
		if ctx.Err() == nil && automatic && input.Profile.Effort == "" && fallback != "" {
			if input.Profile.Host == "codex" {
				source = chatCorrectionSession("codex", codexThreadID(out.first.String()), dir, piDir, source)
				if source == nil {
					return chatTurnResult{}, chatRunError(ctx, input, err, detail)
				}
			}
			input.Profile.Effort = fallback
			b.mu.Lock()
			b.steering = guidance
			b.mu.Unlock()
			continue
		}
		return chatTurnResult{}, chatRunError(ctx, input, err, detail)
	}

	id = chatNativeTurnID(input.Profile.Host, id, source, piDir, out)
	if reply == "" && taskProblem == "" && stagedTasks == nil {
		return chatTurnResult{}, chatRunError(ctx, input, errors.New("no assistant message"), detail)
	}
	if id == "" {
		return chatTurnResult{}, errors.New("the tool did not return a session ID")
	}
	if source != nil && source.NativeID != id {
		return chatTurnResult{}, errors.New("the tool returned a different session ID")
	}
	result := chatTurnResult{ID: chatID(input.Profile.Host, "", id), NativeID: id, Reply: reply, Usage: chatReplyUsage(input.Profile.Host, out.Bytes())}
	if automatic && input.Profile.Effort != "" {
		if b.recoveredEfforts == nil {
			b.recoveredEfforts = make(map[chatEffortKey]string)
		}
		b.recoveredEfforts[chatEffortKey{id, input.Profile.Model}] = input.Profile.Effort
		result.RecoveredEffort = input.Profile.Effort
	}
	if taskStage != nil {
		result.TaskError = taskProblem
		if taskProblem == "" {
			// All format validation completed in the scoped tool. Live
			// business failures may be partial: report them, never rerun.
			result.Tasks, err = applyChatTaskRequests(ctx, b.core, b.createTask, initial, input.Profile.Host+"/"+result.ID, taskNonce, stagedTasks)
			if err != nil {
				result.TaskError = err.Error()
			}
		}
	}
	return result, nil
}

func chatNativeTurnID(host, id string, source *chatHistoryItem, piDir string, out *dispatchOutput) string {
	if id == "" && host == "codex" {
		id = codexThreadID(out.first.String())
	}
	if id == "" && host == "pi" {
		id = piChatNativeID(out.first.Bytes())
	}
	if source != nil && id == "" {
		id = source.NativeID
	}
	if piDir != "" && id == "" {
		items := discoverChatHistory([]chatSourceRoot{{host, piDir}})
		if len(items) > 0 {
			id = items[0].NativeID
		}
	}
	return id
}

func chatCorrectionSession(host, id, dir, piDir string, source *chatHistoryItem) *chatHistoryItem {
	if source != nil {
		if source.NativeID == id && source.Host == host {
			return source
		}
		return nil
	}
	if host == "codex" || host == "claude" {
		if _, err := uuid.Parse(id); err != nil {
			return nil
		}
		return &chatHistoryItem{Host: host, NativeID: id, Directory: dir, Resumable: true}
	}
	if piDir != "" {
		for _, item := range discoverChatHistory([]chatSourceRoot{{host, piDir}}) {
			if item.NativeID == id && item.Host == host && item.Resumable && sameChatDirectory(item.Directory, dir) {
				return &item
			}
		}
	}
	return nil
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
		if q.Get("action") == "profile" {
			b.chatProfile(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			switch q.Get("action") {
			case "metrics":
				if b.metrics == nil {
					writeDispatchJSON(w, []dispatchMetric{})
					return
				}
				writeDispatchJSON(w, b.metrics.metricsSnapshot())
			case "skills":
				writeDispatchJSON(w, localChatSkills(chatHomeDir()))
			case "hosts":
				writeDispatchJSON(w, chatHostList())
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
					writeDispatchJSON(w, map[string]any{"item": item, "messages": record.Messages[start:end], "more": start > 0, "usage": record.Usage})
					return
				}
				http.NotFound(w, r)
			default:
				http.NotFound(w, r)
			}
		case http.MethodPost:
			if q.Get("action") == "steer" {
				b.steer(w, r)
				return
			}
			if q.Get("action") != "" {
				http.NotFound(w, r)
				return
			}
			var input chatTurn
			var dir string
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				var err error
				dir, err = os.MkdirTemp("", "slate-attachments-")
				if err != nil {
					http.Error(w, "Unable to prepare attachments", 500)
					return
				}
				defer os.RemoveAll(dir)
			}
			if readChatTurn(w, r, &input, dir) != nil {
				http.Error(w, "Invalid conversation request", 400)
				return
			}
			if input.TaskBoardID <= 0 {
				http.Error(w, "Select a project to create task cards.", http.StatusBadRequest)
				return
			}
			if r.Header.Get("Accept") == "application/x-ndjson" {
				b.streamTurn(w, r, input)
				return
			}
			result, err := b.run(r.Context(), input)
			if failure, ok := errors.AsType[*chatFailure](err); ok {
				w.WriteHeader(http.StatusUnprocessableEntity)
				writeDispatchJSON(w, failure)
				return
			}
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
