package desktop

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"
)

type hostSpec struct {
	id, name string
	names    []string
	efforts  []string
}

var desktopHosts = []hostSpec{
	{"claude", "Claude Code", []string{"claude"}, []string{"low", "medium", "high", "xhigh", "max"}},
	{"codex", "Codex", []string{"codex"}, []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}},
	{"pi", "Pi", []string{"pi"}, []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}},
	{"on-my-pi", "Oh My Pi", []string{"omp", "on-my-pi"}, []string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "auto"}},
}

type availableHost struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Available bool     `json:"available"`
	Efforts   []string `json:"efforts"`
}

// lookupDesktopHost 从 PATH 和 Finder 启动应用时常见的安装目录查找工具。
func lookupDesktopHost(id string) (string, error) {
	return lookupDesktopHostIn(id, desktopToolDirs())
}

// Explicit directory injection lets host discovery fixtures test isolated
// versioned installs without accidentally finding the owner's real tools.
func lookupDesktopHostIn(id string, dirs []string) (string, error) {
	spec := dispatchHostSpec(id)
	if spec == nil {
		return "", errHostUnavailable
	}
	for _, name := range spec.names {
		if executable, err := exec.LookPath(name); err == nil {
			return executable, nil
		}
		for _, dir := range dirs {
			if executable, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
				return executable, nil
			}
		}
	}
	return "", errHostUnavailable
}

func desktopToolDirs() []string {
	return desktopToolDirsWithSystem([]string{"/opt/homebrew/bin", "/usr/local/bin"})
}
func desktopToolDirsWithSystem(system []string) []string {
	dirs := slices.Clone(system)
	if home, err := os.UserHomeDir(); err == nil {
		for _, sub := range []string{".local/bin", ".npm-global/bin", ".npm/bin", ".volta/bin", ".bun/bin", ".local/share/pnpm", "Library/pnpm", ".yarn/bin", ".asdf/shims", ".local/share/mise/shims", "AppData/Roaming/npm", "AppData/Local/pnpm"} {
			dirs = append(dirs, filepath.Join(home, sub))
		}
		// Finder and desktop launchers do not run the user's shell init files.
		// Discover versioned Node installs without sourcing shell scripts.
		nvm := os.Getenv("NVM_DIR")
		if !filepath.IsAbs(nvm) {
			nvm = filepath.Join(home, ".nvm")
		}
		for _, root := range []string{filepath.Join(nvm, "versions/node"), filepath.Join(home, ".local/share/fnm/node-versions"), filepath.Join(home, "Library/Application Support/fnm/node-versions"), filepath.Join(home, ".local/share/mise/installs/node"), filepath.Join(home, ".asdf/installs/nodejs")} {
			entries, _ := os.ReadDir(root)
			slices.Reverse(entries)
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				dir := filepath.Join(root, entry.Name())
				if filepath.Base(root) == "node-versions" {
					dir = filepath.Join(dir, "installation")
				}
				dirs = append(dirs, filepath.Join(dir, "bin"))
			}
		}
	}
	return dirs
}

func desktopHostPath(executable string) string {
	bin := filepath.Dir(executable)
	dirs := append(filepath.SplitList(os.Getenv("PATH")), bin)
	dirs = append(dirs, desktopToolDirs()...)
	// A Homebrew Node formula may be keg-only, so node is absent from the prefix's bin.
	for _, brewBin := range []string{bin, "/opt/homebrew/bin", "/usr/local/bin"} {
		if filepath.Base(brewBin) != "bin" || !filepath.IsAbs(brewBin) {
			continue
		}
		opt := filepath.Join(filepath.Dir(brewBin), "opt")
		if dir := homebrewNodeBin(opt); dir != "" && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

func homebrewNodeBin(opt string) string {
	bin := filepath.Join(opt, "node", "bin")
	if _, err := exec.LookPath(filepath.Join(bin, "node")); err == nil {
		return bin
	}
	entries, _ := os.ReadDir(opt)
	var latest string
	var major int
	for _, entry := range entries {
		version, ok := strings.CutPrefix(entry.Name(), "node@")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(version)
		if err != nil || n <= major {
			continue
		}
		bin := filepath.Join(opt, entry.Name(), "bin")
		if _, err := exec.LookPath(filepath.Join(bin, "node")); err == nil {
			latest, major = bin, n
		}
	}
	return latest
}

type dispatchReply struct {
	structured               *structuredDispatchReceipt
	feedbackExpected         *kanban.CardDetail // trusted original or refreshed review fence for late feedback
	feedbackRefs             reviewFeedbackRefs
	feedbackSafeExit         bool
	deferred                 bool
	continuationExhausted    bool
	hostCleanup              int
	uploadedScreenshotTokens []string
	Outcome                  string                `json:"outcome"`
	Summary                  string                `json:"summary"`
	Items                    string                `json:"items"`
	Replies                  []kanban.ReworkItem   `json:"replies,omitempty"`
	DeliveryScope            *kanban.DeliveryScope `json:"delivery_scope,omitempty"`
}

type dispatchHost func(ctx context.Context, profile dispatchProfile, dir, prompt string, readOnly bool, session dispatchSession) (dispatchReply, error)

var (
	errEnvelope                = errors.New("missing or invalid result envelope")
	errReceiptSize             = mcpapi.ErrReceiptSize
	errReceiptObservationLimit = mcpapi.ErrReceiptObservationLimit
	errReceiptFields           = mcpapi.ErrReceiptFields
	errReceiptJSON             = errors.New("invalid receipt JSON")
	errReceiptScope            = errors.New("invalid receipt delivery scope")
	errHostStart               = errors.New("could not start host")
	errHostExit                = errors.New("host exited unsuccessfully")
	errHostReported            = errors.New("provider returned an error")
	errMissingReceipt          = errors.New("host returned no receipt")
	errHostUnavailable         = errors.New("selected host executable is unavailable")
	errProviderBackoff         = errors.New("provider rate limit or usage quota")
	errUnconfirmedRun          = mcpapi.ErrUnconfirmedRun
	// errHostRunFailed 表示宿主进程没能正常跑完（异常退出、没有回执或自报错误）。
	// 网络中断、账号或额度故障最常见，过一阵多半会恢复，值得自动重试；
	// 宿主跑完但内容不合格不带这个标记。它总是和 errUnconfirmedRun 一起返回。
	errHostRunFailed           = errors.New("host process did not finish")
	errHostCrashed             = errors.Join(errUnconfirmedRun, errHostRunFailed)
	errHostNoSession           = errors.New("host did not establish a resumable session")
	errHostConnectivity        = errors.Join(errHostCrashed, errors.New("host connectivity failure"))
	errHostNodeUnavailable     = errors.New("host launcher could not find Node.js")
	errHostOutputPipes         = errors.New("native CLI exited but output pipes did not drain; descendant completion is unconfirmed")
	errHostCompletionStalled   = errors.New("native CLI did not exit normally after accepting its final result and cleaning its isolated child processes")
	errHostTerminalUnconfirmed = errors.New("accepted MCP receipt is missing a confirmed native CLI success result for this session")
	errHostNativeResultMissing = errors.New("native CLI exited without an accepted MCP receipt")
	errHostMCPTimeout          = errors.New("local dispatch MCP operation timed out")
)

// localDispatchHost 在本机启动选定的宿主程序，把提示词交给它，等它回报最终的 JSON 回执。
// readOnly 为真时宿主只能读（准备任务）：Codex 仍用只读沙箱，Claude 用 plan 模式。
// 为假时可在 dir 里写文件、构建和跑测试（研发和审查）：Codex 与 Claude 在真机上直接跑，不启用沙箱或逐项审批。
// 可写运行仍单独配一份放在系统临时目录里的私有 GOCACHE，运行结束就删除，避免把编译缓存写进任务工作树。
// 宿主异常退出、超时或回执不合格都按"结果未确认"处理，由调用方决定怎么恢复。
func localDispatchHost(ctx context.Context, profile dispatchProfile, dir, prompt string, readOnly bool, session dispatchSession) (reply dispatchReply, resultErr error) {
	if !profile.valid(ctx) || profile.Model == "" {
		return dispatchReply{}, errHostUnavailable
	}
	host := profile.Host
	var cleaned int
	defer func() { reply.hostCleanup += cleaned }()
	readOnly = readOnly || session.receiptOnly || session.guardReceipt || session.prepareURL != ""
	// Never immediately retry a persistent task by opening a new conversation
	// when the previous CLI failed before establishing a resumable one.
	defer func() {
		if session.dir != "" && errors.Is(resultErr, errUnconfirmedRun) && !session.hasConversation(host) {
			resultErr = errors.Join(resultErr, errHostNoSession)
		}
	}()
	executable, err := lookupDesktopHost(host)
	if err != nil {
		return dispatchReply{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Minute)
	defer cancel()
	var args []string
	var finalFile, promptFile string
	var claudeExpectedID string
	threadID, err := session.priorThread()
	if err != nil {
		return dispatchReply{}, err
	}
	if session.expectedNative != "" && session.nativePromptIdentity(host) != session.expectedNative {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errHostNoSession)
	}
	if session.mustResume && (session.dir == "" || !session.hasConversation(host) || ((host == "codex" || host == "claude") && threadID == "")) {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errHostNoSession)
	}
	prompt = appendDispatchSessionName(prompt, session.name)
	url := session.prepareURL
	toolNames := session.prepareTools
	if session.reviewURL != "" {
		url = session.reviewURL
		toolNames = []string{"search_cards", "defer_review"}
		if session.resultTool != nil {
			toolNames = append(toolNames, "submit_result")
		}
	} else if session.resultURL != "" {
		url = session.resultURL
		toolNames = []string{"submit_result"}
	}
	if session.resultTool.HasTaskContext() {
		toolNames = append(toolNames, "get_task_context")
	}
	if session.resultTool.HasAcceptanceScope() {
		toolNames = append(toolNames, "get_acceptance_matrix", "start_acceptance_batch", "finish_acceptance_batch", "put_acceptance_criterion", "start_test_run", "finish_test_run", "record_acceptance_evidence", "correct_acceptance_evidence", "classify_baseline_failure")
	}
	if session.resultTool.HasFixedAcceptance() {
		toolNames = append(toolNames, "run_fixed_acceptance")
	}
	if session.guardReceipt {
		// Guard has exactly two scoped capabilities, never preparation or
		// acceptance mutation tools, even if a future caller misconfigures it.
		if session.resultURL == "" || session.resultTool == nil || session.prepareURL != "" || session.reviewURL != "" || session.dir != "" || session.resultTool.HasTaskContext() || session.resultTool.HasAcceptanceScope() {
			return dispatchReply{}, errors.New("invalid guard capability scope")
		}
		toolNames = []string{"submit_result"}
		if session.resultTool.HasGuardEvidence() {
			toolNames = append(toolNames, "get_guard_evidence")
		}
	}
	if session.prepareURL != "" {
		if session.guardReceipt || session.reviewURL != "" || session.resultURL != "" || session.resultTool != nil ||
			!slices.Contains(session.prepareTools, "update_card") || len(session.prepareTools) > 2 ||
			(len(session.prepareTools) == 2 && !slices.Contains(session.prepareTools, "search_cards")) {
			return dispatchReply{}, errors.New("invalid preparation capability scope")
		}
		toolNames = session.prepareTools
	}
	minimalScope := session.guardReceipt || session.prepareURL != ""
	toolList, _ := json.Marshal(toolNames)
	if session.dual && host == "codex" {
		return localDualCodexHost(ctx, executable, dir, prompt, profile, readOnly, session, toolNames)
	}
	switch host {
	case "codex":
		tmp, err := os.MkdirTemp("", "slate-desktop-receipt-")
		if err != nil {
			return dispatchReply{}, err
		}
		defer os.RemoveAll(tmp)
		finalFile = filepath.Join(tmp, "last-message")
		schema := filepath.Join(tmp, "receipt.json")
		receiptSchema := `{"type":"object","properties":{"outcome":{"type":"string"},"summary":{"type":"string"},"items":{"type":"string"}},"required":["outcome","summary","items"],"additionalProperties":false}`
		if session.requireScope {
			receiptSchema = `
{"type":"object","properties":{"outcome":{"type":"string","enum":["ready","reported","blocked","continue"]},"summary":{"type":"string"},"items":{"type":"string"},"replies":{"type":["array","null"],"items":{"type":"object","properties":{"id":{"type":"string"},"text":{"type":"string"}},"required":["id","text"],"additionalProperties":false}},"delivery_scope":{"type":["object","null"],"properties":{"kind":{"type":"string","enum":["prototype","full","limited","integration"]},"unverified":{"type":["array","null"],"items":{"type":"object","properties":{"item":{"type":"string"},"owner":{"type":"string"}},"required":["item","owner"],"additionalProperties":false}},"follow_up_of":{"type":["array","null"],"items":{"type":"integer"}},"regression_of":{"type":["array","null"],"items":{"type":"integer"}},"verifies":{"type":["array","null"],"items":{"type":"integer"}}},"required":["kind","unverified","follow_up_of","regression_of","verifies"],"additionalProperties":false}},"required":["outcome","summary","items","replies","delivery_scope"],"additionalProperties":false}
`
		}
		if session.reviewURL != "" {
			receiptSchema = `{"type":"object","properties":{"outcome":{"type":"string","enum":["passed","failed","waiting","blocked","continue"]},"summary":{"type":"string"},"items":{"type":"string"}},"required":["outcome","summary","items"],"additionalProperties":false}`
		}
		if session.structuredReceipt {
			receiptSchema = string(sessionReceiptSchema(session))
		}
		if err := os.WriteFile(schema, []byte(receiptSchema), 0o600); err != nil {
			return dispatchReply{}, err
		}
		var scopedMemoryFlags []string
		if session.structuredReceipt && session.resultTool != nil && !minimalScope {
			scopedMemoryFlags = codexScopedMemoryFlags(ctx, executable, dir)
		}
		if minimalScope {
			flags, err := codexGuardIsolatedArgs(ctx, executable, dir, url, toolList)
			if err != nil {
				return dispatchReply{}, err
			}
			args = append([]string{"-a", "never", "-C", dir, "-c", `sandbox_mode="read-only"`}, flags...)
			args = append(args, "exec")
		} else if readOnly {
			args = []string{"-a", "never", "-C", dir, "-c", `sandbox_mode="read-only"`}
			if url != "" {
				args = append(args, "-c", fmt.Sprintf(`mcp_servers={slate={url=%q,enabled_tools=%s}}`, url, toolList))
			}
			args = append(args, scopedMemoryFlags...)
			args = append(args, "exec")
		} else {
			args = []string{"-C", dir, "--dangerously-bypass-approvals-and-sandbox"}
			if url != "" {
				args = append(args, "-c", fmt.Sprintf(`mcp_servers={slate={url=%q,enabled_tools=%s}}`, url, toolList))
			}
			args = append(args, scopedMemoryFlags...)
			args = append(args, "exec")
		}
		if threadID != "" {
			args = append(args, "resume")
		} else if session.dir == "" {
			args = append(args, "--ephemeral")
		}
		if minimalScope {
			args = append(args, "--skip-git-repo-check")
		}
		args = append(args, profile.modelArgs()...)
		args = append(args, "--json")
		if session.prepareURL == "" && !session.structuredReceipt {
			args = append(args, "--output-last-message", finalFile, "--output-schema", schema)
		}
		if threadID != "" {
			args = append(args, threadID)
		}
		args = append(args, "-")
	case "claude":
		args = []string{"--print", "--output-format", "stream-json", "--verbose", "--include-partial-messages"}
		args = append(args, profile.modelArgs()...)
		if session.dir == "" {
			args = append(args, "--no-session-persistence")
		} else if threadID != "" {
			claudeExpectedID = threadID
			args = append(args, "--resume", threadID, "--name", session.name)
		} else {
			claudeExpectedID = uuid.NewV4().String()
			args = append(args, "--session-id", claudeExpectedID, "--name", session.name)
		}
		if minimalScope {
			args = append(args, claudeGuardArgs(url, toolNames)...)
		} else if readOnly {
			if session.resultURL != "" {
				args = append(args, "--permission-mode", "dontAsk", "--strict-mcp-config", "--mcp-config", fmt.Sprintf(`{"mcpServers":{"slate":{"type":"http","url":%q}}}`, url), "--tools", "Read,Glob,Grep", "--allowedTools", "Read,Glob,Grep,mcp__slate__"+strings.Join(toolNames, ",mcp__slate__"))
			} else {
				args = append(args, "--permission-mode", "plan")
			}
		} else {
			args = append(args, "--dangerously-skip-permissions")
			if url != "" {
				args = append(args, "--strict-mcp-config", "--mcp-config", fmt.Sprintf(`{"mcpServers":{"slate":{"type":"http","url":%q}}}`, url))
			}
		}
	case "pi", "on-my-pi":
		tmp, err := os.MkdirTemp("", "slate-desktop-task-")
		if err != nil {
			return dispatchReply{}, err
		}
		defer os.RemoveAll(tmp)
		promptFile = filepath.Join(tmp, "instructions.md")
		if err := os.WriteFile(promptFile, []byte(prompt), 0o600); err != nil {
			return dispatchReply{}, err
		}
		args = []string{"--print", "--mode", "json"}
		args = append(args, profile.modelArgs()...)
		sessionArgs, err := session.piArgs(host)
		if err != nil {
			return dispatchReply{}, err
		}
		args = append(args, sessionArgs...)
		if url != "" {
			extension := filepath.Join(tmp, "slate-tools.ts")
			if err := os.WriteFile(extension, []byte(fmt.Sprintf(piDispatchTool, string(sessionReceiptSchema(session)), toolList, url)), 0600); err != nil {
				return dispatchReply{}, err
			}
			args = append(args, "--extension", extension)
			if minimalScope {
				args = append(args, piGuardArgs(host, toolNames)...)
			} else if readOnly {
				args = append(args, "--tools", "read,grep,find,ls,"+strings.Join(toolNames, ","))
			}
		} else if readOnly {
			args = append(args, "--tools", "read,grep,find,ls")
		}
		args = append(args, "--", "@"+promptFile, "Follow the attached task instructions.")
	}
	var piCursor piDeliveryCursor
	var piCursorOK bool
	if session.deliveredNative != nil && (host == "pi" || host == "on-my-pi") {
		piCursor, piCursorOK = beginPiDelivery(session.dir)
	}
	if session.nativeDelivery != nil {
		session.nativeDelivery.host = host
		session.nativeDelivery.expected = threadID
		if host == "claude" {
			session.nativeDelivery.expected = claudeExpectedID
		}
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	configureDispatchProcess(cmd)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "PATH="+desktopHostPath(executable))
	if !readOnly {
		cache, err := os.MkdirTemp("", "slate-desktop-gocache-")
		if err != nil {
			return dispatchReply{}, err
		}
		defer os.RemoveAll(cache)
		cmd.Env = append(cmd.Env, "GOCACHE="+cache)
	}
	cmd.WaitDelay = 5 * time.Second
	if finalFile != "" || host == "claude" {
		cmd.Stdin = strings.NewReader(prompt)
	}
	stdout, stderr := newDispatchOutput(), newDispatchOutput()
	outWriter, flushOut := terminalDispatchOutput(ctx, stdout, false)
	errWriter, flushErr := terminalDispatchOutput(ctx, stderr, true)
	var claude claudeDispatchStream
	var completion *dispatchHostCompletion
	if session.structuredReceipt && session.resultTool != nil {
		completion = newDispatchCompletion(session.resultTool, session.stopTools)
		cmd.WaitDelay = dispatchCompletionGrace + 5*time.Second
		if dispatchChildCleanupSupported {
			configureDispatchCompletionProcess(cmd)
		}
	}
	if host == "claude" {
		claude.status = "missing"
		outWriter = io.MultiWriter(outWriter, &claude)
	}
	if url == "" {
		toolNames = nil
	}
	var usageCursor *claudeUsageCursor
	if host == "claude" && claudeExpectedID != "" {
		usageCursor = beginClaudeUsageCursor(cmd.Dir, claudeUsageConfig(cmd.Env), claudeExpectedID)
	}
	var codexUsage *codexUsageCursor
	if host == "codex" && session.dir != "" {
		codexUsage = beginCodexUsageCursor(cmd.Dir, codexUsageConfig(cmd.Env), threadID)
	}
	outWriter, finishUsage := meteredDispatchOutput(ctx, outWriter, profile, toolNames, func(usage kanban.TokenUsage) kanban.TokenUsage {
		// Even on abnormal native exit, an exact initialized session and
		// terminal requestRef records in its new append can report real
		// confirmed subrequest usage, not an estimated whole CLI total.
		if usageCursor != nil && (claude.initializedSession == claudeExpectedID || claude.envelope != nil && claude.envelope.SessionID == claudeExpectedID) &&
			(claude.initializedSession == "" || claude.initializedSession == claudeExpectedID) &&
			(claude.envelope == nil || claude.envelope.SessionID == "" || claude.envelope.SessionID == claudeExpectedID) {
			return usageCursor.complete(usage, claudeExpectedID)
		}
		if codexUsage != nil {
			return codexUsage.complete(usage, stdout.first.String())
		}
		return usage
	})
	if session.promptCompacted != nil {
		outWriter = io.MultiWriter(outWriter, &dispatchCompactionObserver{flag: session.promptCompacted})
	}
	if session.nativeDelivery != nil && (host == "codex" || host == "claude") {
		outWriter = io.MultiWriter(outWriter, session.nativeDelivery)
	}
	cmd.Stdout, cmd.Stderr = outWriter, errWriter
	runErr := cmd.Start()
	if runErr == nil {
		untrack := hostTrackerFrom(ctx).add(cmd.Process.Pid)
		if completion != nil {
			runErr, cleaned = completion.wait(ctx, cmd)
		} else {
			runErr = cmd.Wait()
		}
		untrack()
	}
	claude.flush()
	if session.deliveredNative != nil && cmd.Process != nil {
		if session.nativeDelivery != nil && (host == "codex" || host == "claude") {
			*session.deliveredNative = session.nativeDelivery.confirmed()
		}
		if piCursorOK {
			*session.deliveredNative = piCursor.complete(session.dir, promptFile, prompt)
		}
	}
	finishUsage()
	if cleaned > 0 {
		_, _ = fmt.Fprintf(errWriter, "Slate: cleaned %d isolated child process(es) after accepted MCP receipt; CLI exit is still required.\n", cleaned)
	}
	if entry, ok := ctx.Value(dispatchTranscriptContextKey{}).(*dispatchTranscript); ok {
		proc := &dispatchProcessMetric{Envelope: claude.status, Started: cmd.Process != nil, Persistent: session.dir != "", StdoutBytes: stdout.size, StderrBytes: stderr.size}
		if cmd.ProcessState != nil {
			proc.ExitCode = new(cmd.ProcessState.ExitCode())
		}
		entry.store.mu.Lock()
		entry.metric.Process = proc
		entry.store.mu.Unlock()
	}
	lastAssistant := flushOut()
	flushErr()
	// A bounded program-validation shutdown cancels this invocation before
	// native EOF. Persist only a positively observed session identity first
	// so a later guard-authorized continuation can resume the same context.
	if completion != nil && host == "claude" && claudeExpectedID != "" &&
		(claude.initializedSession == claudeExpectedID || (claude.envelope != nil && claude.envelope.SessionID == claudeExpectedID)) {
		if err := session.rememberThread(claudeExpectedID); err != nil {
			return dispatchReply{}, errors.Join(runErr, err)
		}
	}
	if completion != nil && host == "codex" {
		if err := session.rememberThread(codexThreadID(stdout.first.String())); err != nil {
			return dispatchReply{}, errors.Join(runErr, err)
		}
	}
	if ctx.Err() != nil {
		return dispatchReply{}, ctx.Err()
	}
	if runErr != nil && cmd.Process == nil {
		return dispatchReply{}, errors.Join(errHostCrashed, errHostStart)
	}
	if session.prepareURL != "" {
		if runErr != nil {
			return dispatchReply{}, errors.Join(errHostCrashed, errHostExit)
		}
		if claude.envelope != nil && claude.envelope.IsError {
			return dispatchReply{}, errHostReported
		}
		// Optional preparation has no formal receipt, but argument correction
		// can resume only an actual established native conversation.
		if host == "codex" {
			if err := session.rememberThread(codexThreadID(stdout.first.String())); err != nil {
				return dispatchReply{}, err
			}
		} else if host == "claude" && claude.envelope != nil {
			if err := session.rememberThread(claude.envelope.SessionID); err != nil {
				return dispatchReply{}, err
			}
		}
		return dispatchReply{}, nil
	}
	if host == "codex" {
		if err := session.rememberThread(codexThreadID(stdout.first.String())); err != nil {
			return dispatchReply{}, err
		}
	}
	raw := stdout.Bytes()
	if session.structuredReceipt && errors.Is(runErr, exec.ErrWaitDelay) {
		return dispatchReply{}, errors.Join(errHostOutputPipes, runErr)
	}
	if errors.Is(runErr, errHostCompletionStalled) || errors.Is(runErr, errHostTerminalUnconfirmed) || errors.Is(runErr, errHostNativeResultMissing) {
		return dispatchReply{}, runErr
	}
	// Native EOF and the final tool HTTP response can race. Close this
	// invocation's private transport, then wait only a bounded time for
	// actual receipt state. The stdout observer itself never waits on it.
	if session.resultTool != nil {
		session.resultTool.Seal()
		if session.stopTools != nil {
			session.stopTools()
		}
		drainCtx, cancelDrain := context.WithTimeout(ctx, 10*time.Second)
		e := session.resultTool.Drain(drainCtx)
		cancelDrain()
		if e != nil {
			return dispatchReply{}, errors.Join(errHostMCPTimeout, e)
		}
	}
	if ctx.Err() != nil {
		return dispatchReply{}, ctx.Err()
	}
	// For successful OS exit, the scoped MCP state is the only verdict.
	// Claude may emit stale error/result envelopes while continuing work.
	if session.structuredReceipt && runErr == nil {
		if session.resultTool != nil {
			if saved, ok := session.resultTool.Accepted(); ok {
				if session.guardReceipt {
					return dispatchReply{}, nil
				}
				return parseStructuredReceipt(saved, session.reviewReceipt)
			}
		}
		if session.resultTool != nil && session.resultTool.HasSubmission() {
			cause := session.resultTool.LastFailure()
			if isLocalMCPFault(cause) {
				return dispatchReply{}, cause
			}
			if cause != nil && !errors.Is(cause, mcpapi.ErrResultSchema) && developmentFormatError(cause) == nil {
				return dispatchReply{}, cause
			}
			if format := developmentFormatError(cause); format != nil {
				return dispatchReply{}, format
			}
			return dispatchReply{}, structuredFormat(session.resultTool.LastError())
		}
		return dispatchReply{}, errHostNativeResultMissing
	}
	if !session.structuredReceipt && host == "claude" && claude.envelope != nil {
		envelope := claude.envelope
		if err := session.rememberThread(envelope.SessionID); err != nil {
			return dispatchReply{}, err
		}
		raw = nil
		if envelope.Result != nil {
			raw = []byte(*envelope.Result)
		}
		if envelope.IsError {
			if providerBackoff(string(raw)) {
				return dispatchReply{}, errProviderBackoff
			}
			return dispatchReply{}, errors.Join(errHostCrashed, errHostReported)
		}
	}
	if ctx.Err() != nil {
		return dispatchReply{}, ctx.Err()
	}
	if runErr != nil {
		diagnostic := stderr.String()
		if providerBackoff(diagnostic) {
			return dispatchReply{}, errProviderBackoff
		}
		if exit, ok := errors.AsType[*exec.ExitError](runErr); ok && exit.ExitCode() == 127 &&
			(strings.Contains(diagnostic, "env: node: No such file or directory") || strings.Contains(diagnostic, "env: ‘node’: No such file or directory")) {
			return dispatchReply{}, errHostNodeUnavailable
		}
		if hostConnectivityFailure(diagnostic + "\n" + stdout.String()) {
			return dispatchReply{}, errHostConnectivity
		}
		return dispatchReply{}, errors.Join(errHostCrashed, errHostExit)
	}
	if host == "claude" && claude.envelope == nil {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errEnvelope)
	}
	if finalFile != "" {
		raw, err = os.ReadFile(finalFile)
		if err != nil {
			if hostConnectivityFailure(stderr.String() + "\n" + stdout.String()) {
				return dispatchReply{}, errHostConnectivity
			}
			return dispatchReply{}, errors.Join(errHostCrashed, errMissingReceipt)
		}
	}
	if host == "pi" || host == "on-my-pi" {
		// A large agent_end can evict the final message_end from the raw ring.
		if _, text := chatReply(host, raw); text != "" {
			raw = []byte(text)
		} else if lastAssistant != "" {
			raw = []byte(lastAssistant)
		}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errMissingReceipt)
	}
	reply, err = parseDispatchReply(raw)
	if err == nil {
		err = checkHostScope(reply, session.requireScope)
	}
	if err != nil || session.dir == "" || reply.Outcome == "blocked" {
		return reply, err
	}
	if !session.hasConversation(host) {
		return dispatchReply{}, errUnconfirmedRun
	}
	return reply, nil
}

// parseDispatchReply 把宿主的最终输出解析成回执，格式或长度不合格就按"结果未确认"处理。
// codex 有 JSON Schema 约束，items 一定是字符串；claude 等没有约束的宿主常把空的 items 写成
// 空数组或 null，把任务项写成字符串数组。内容合格就接受并换算成换行分隔的字符串，
// 其余类型（对象、非字符串元素）仍视为不合格。
func parseDispatchReply(raw []byte) (dispatchReply, error) {
	var wire struct {
		Outcome       string                `json:"outcome"`
		Summary       string                `json:"summary"`
		Items         any                   `json:"items"`
		Replies       []kanban.ReworkItem   `json:"replies"`
		DeliveryScope *kanban.DeliveryScope `json:"delivery_scope"`
	}
	raw = bytes.TrimSpace(raw)
	raw = bytes.TrimPrefix(raw, []byte("\x60\x60\x60json\n"))
	raw = bytes.TrimSuffix(raw, []byte("\n\x60\x60\x60"))
	if len(raw) > 64*1024 {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errReceiptSize)
	}
	if err := json.Unmarshal(raw, &wire, json.RejectUnknownMembers(true)); err != nil {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errReceiptJSON, err)
	}
	items, ok := replyItems(wire.Items)
	if len([]rune(wire.Summary)) > 14000 || len([]rune(items)) > 6000 {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errReceiptSize)
	}
	if !ok {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errReceiptFields, errors.New("items must be a Markdown checklist string"))
	}
	if strings.TrimSpace(wire.Summary) == "" {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errReceiptFields, errors.New("summary is required and must not be empty"))
	}
	if strings.TrimSpace(wire.Outcome) == "" {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errReceiptFields, errors.New("outcome is required"))
	}
	return dispatchReply{Outcome: wire.Outcome, Summary: wire.Summary, Items: items, Replies: wire.Replies, DeliveryScope: wire.DeliveryScope}, nil
}

// replyItems 把回执里的 items 统一成字符串：缺省或 null 为空，字符串原样，字符串数组按行拼接；
// 其他类型返回 false。
func replyItems(value any) (string, bool) {
	switch v := value.(type) {
	case nil:
		return "", true
	case string:
		return v, true
	case []any:
		lines := make([]string, len(v))
		for i, element := range v {
			line, ok := element.(string)
			if !ok {
				return "", false
			}
			lines[i] = line
		}
		return strings.Join(lines, "\n"), true
	}
	return "", false
}

func providerBackoff(message string) bool {
	message = strings.ToLower(message)
	for _, indicator := range []string{"rate_limit_exceeded", "rate_limit_error", "insufficient_quota", "usage_limit_reached", "credit balance is too low", "usage limit has been reached", "you've hit your usage limit", "you’ve hit your usage limit", "429 too many requests", "rate limit reached", "rate limit exceeded"} {
		if strings.Contains(message, indicator) {
			return true
		}
	}
	return false
}

func keyForBranch(key string) (string, error) {
	for _, c := range key {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return "", fmt.Errorf("invalid card key")
		}
	}
	return key, nil
}

// Host output is used only for parsing. Limit capture and never log provider
// transcripts or error bodies that may contain credentials or task content.
type dispatchOutput struct {
	size  int64
	buf   bytes.Buffer
	first bytes.Buffer
}

func newDispatchOutput() *dispatchOutput { return &dispatchOutput{} }

func (o *dispatchOutput) Bytes() []byte  { return o.buf.Bytes() }
func (o *dispatchOutput) String() string { return o.buf.String() }

func (o *dispatchOutput) Write(p []byte) (int, error) {
	o.size += int64(len(p))
	n := len(p)
	if room := (64 << 10) - o.first.Len(); room > 0 {
		_, _ = o.first.Write(p[:min(room, n)])
	}
	const limit = 1 << 20
	if o.buf.Len()+n > limit {
		if n >= limit {
			o.buf.Reset()
			p = p[n-limit:]
		} else {
			o.buf.Next(o.buf.Len() + n - limit)
		}
	}
	_, _ = o.buf.Write(p)
	return n, nil
}

func hostConnectivityFailure(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "workspace routing discovery timed out") ||
		strings.Contains(message, "transport channel closed") ||
		strings.Contains(message, "failed to refresh available models: request timed out")
}

// The native session name is task-specific and must never precede the
// stable operating contract (the CLI owns the actual conversation ID).
func appendDispatchSessionName(prompt, name string) string {
	if name == "" {
		return prompt
	}
	return prompt + fmt.Sprintf("\nSlate task session (data): %q", name)
}
