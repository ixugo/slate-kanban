package desktop

import (
	"bufio"
	"context"
	"crypto/sha256"
	stdjson "encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
	"uuid"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

var errDualToolCompatibility = errors.New("automatic dual-session tool compatibility blocked")

// Use a configuration-only capability probe (not a model call). Codex
// recursively merges MCP maps; the new mode must not expose existing global
// Slate or other unrelated MCP servers. Hooks are disabled for this private
// invocation so ordinary agent-to-agent turns do not create external effects.
func dualCodexScopedArgs(ctx context.Context, exe, dir, url string, tools []byte, session dispatchSession) ([]string, error) {
	flags := []string{"--disable", "hooks", "--disable", "apps", "--disable", "plugins", "--disable", "memories", "--disable", "external_agent_memory_import", "--disable", "multi_agent", "--disable", "multi_agent_v2", "--disable", "skill_mcp_dependency_install", "-c", `web_search="disabled"`}
	if session.peerOnly {
		flags = append(flags, "--disable", "shell_tool")
	}
	rows, err := guardCodexServers(ctx, exe, dir, flags)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256([]byte(session.dir))
	name := fmt.Sprintf("slate_dual_%x", hash[:6])
	flags = append(flags, "-c", fmt.Sprintf(`mcp_servers={%s={url=%q,enabled_tools=%s}}`, name, url, tools))
	for _, r := range rows {
		if r.Name == name {
			return nil, errors.New("dual-session MCP name collision")
		}
		if !r.Enabled {
			continue
		}
		if session.dualAutomatic && r.Name != "slate" {
			return nil, fmt.Errorf("%w (%s); no inherited external MCP may be silently disabled", errDualToolCompatibility, dualExternalMCP)
		}
		if !safeGuardMCPName(r.Name) {
			return nil, errors.New("cannot isolate inherited MCP configuration")
		}
		flags = append(flags, "-c", "mcp_servers."+r.Name+".enabled=false")
	}
	effective, err := guardCodexServers(ctx, exe, dir, flags)
	if err != nil {
		return nil, err
	}
	count := 0
	for _, r := range effective {
		if r.Enabled {
			if r.Name != name {
				return nil, errors.New("dual-session MCP isolation refused")
			}
			count++
		}
	}
	if count != 1 {
		return nil, errors.New("dual-session scoped MCP unavailable")
	}
	return append(flags, "app-server", "--listen", "stdio://"), nil
}

// Keep the run-scoped capability and formal acceptance contract. Native
// commentary or turn.completed alone can never manufacture a passed receipt.
func localDualCodexHost(ctx context.Context, exe, dir, prompt string, profile dispatchProfile, readOnly bool, session dispatchSession, toolNames []string) (dispatchReply, error) {
	if session.dir == "" || !session.structuredReceipt || session.resultTool == nil || session.guardReceipt || session.prepareURL != "" {
		return dispatchReply{}, errors.New("dual-session host requires an owned formal scoped receipt")
	}
	url := session.resultURL
	if session.reviewURL != "" {
		url = session.reviewURL
	}
	if url == "" {
		return dispatchReply{}, errors.New("dual-session result capability unavailable")
	}
	tools, err := stdjson.Marshal(toolNames)
	if err != nil {
		return dispatchReply{}, err
	}
	// The actual worktree may resolve a different inherited configuration
	// from its project root. Never silently remove newly required tools.
	if session.dualAutomatic {
		if reason := dualHostReason(ctx, dir); reason != dualReady {
			return dispatchReply{}, fmt.Errorf("%w (%s); existing protocol retained, no model turn opened", errDualToolCompatibility, reason)
		}
	}
	args, err := dualCodexScopedArgs(ctx, exe, dir, url, tools, session)
	if err != nil {
		return dispatchReply{}, err
	}
	prior, err := session.priorThread()
	if err != nil {
		return dispatchReply{}, err
	}
	env := append(os.Environ(), "PATH="+desktopHostPath(exe))
	cache, err := os.MkdirTemp("", "slate-dual-gocache-")
	if err != nil {
		return dispatchReply{}, err
	}
	defer os.RemoveAll(cache)
	env = append(env, "GOCACHE="+cache)
	stdout, stderr := newDispatchOutput(), newDispatchOutput()
	outWriter, flushOut := terminalDispatchOutput(ctx, stdout, false)
	errWriter, flushErr := terminalDispatchOutput(ctx, stderr, true)
	defer flushOut()
	defer flushErr()
	usageCursor := beginCodexUsageCursor(dir, codexUsageConfig(env), prior)
	outWriter, finishUsage := meteredDispatchOutput(ctx, outWriter, profile, toolNames, func(usage kanban.TokenUsage) kanban.TokenUsage {
		if usageCursor != nil {
			return usageCursor.complete(usage, stdout.first.String(), true)
		}
		return usage
	})
	defer finishUsage()
	if session.promptCompacted != nil {
		outWriter = io.MultiWriter(outWriter, &dispatchCompactionObserver{flag: session.promptCompacted})
	}
	thread, err := runDualCodexTurn(ctx, exe, dir, args, env, profile, prompt, readOnly, session, outWriter, errWriter)
	if session.deliveredNative != nil && thread != "" {
		*session.deliveredNative = thread
	}
	// Always seal/drain exactly this run's endpoint before reading its staged receipt.
	session.resultTool.Seal()
	if session.stopTools != nil {
		session.stopTools()
	}
	drain, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	if e := session.resultTool.Drain(drain); e != nil {
		return dispatchReply{}, errors.Join(errHostMCPTimeout, e, err)
	}
	if err != nil {
		return dispatchReply{}, err
	}
	if ctx.Err() != nil {
		return dispatchReply{}, ctx.Err()
	}
	if thread == "" {
		return dispatchReply{}, errDualTurnUncertain
	}
	if saved, ok := session.resultTool.Accepted(); ok {
		if session.peerOnly {
			return parsePeerLaneReceipt(saved, session.reviewReceipt)
		}
		return parseDispatchReceipt(saved, session.reviewReceipt, true)
	}
	if session.resultTool.HasSubmission() {
		cause := session.resultTool.LastFailure()
		if isLocalMCPFault(cause) {
			return dispatchReply{}, cause
		}
		if cause != nil && !errors.Is(cause, mcpapi.ErrResultSchema) && developmentFormatError(cause) == nil {
			return dispatchReply{}, cause
		}
		if e := developmentFormatError(cause); e != nil {
			return dispatchReply{}, e
		}
		return dispatchReply{}, structuredFormat(session.resultTool.LastError())
	}
	return dispatchReply{}, errHostNativeResultMissing
}

func dualRPCRead(ctx context.Context, rpc *codexRPC, method string, params any) (map[string]any, error) {
	id, err := rpc.request(method, params)
	if err != nil {
		return nil, err
	}
	return rpc.response(ctx, id, nil)
}

func mapSlice(row map[string]any, key string) []map[string]any {
	values, _ := row[key].([]any)
	out := make([]map[string]any, 0, len(values))
	for _, v := range values {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func dualPaged(ctx context.Context, rpc *codexRPC, method, thread, turn string, extra map[string]any) ([]map[string]any, error) {
	var out []map[string]any
	cursor := ""
	seen := map[string]bool{}
	// Bounded native history query. Do not re-inject history into prompts.
	for range 128 {
		p := map[string]any{"threadId": thread, "limit": 100}
		if turn != "" {
			p["turnId"] = turn
		}
		if cursor != "" {
			p["cursor"] = cursor
		}
		for k, v := range extra {
			p[k] = v
		}
		row, e := dualRPCRead(ctx, rpc, method, p)
		if e != nil {
			return nil, e
		}
		if row["data"] == nil {
			return nil, errDualTurnUncertain
		}
		out = append(out, mapSlice(row, "data")...)
		cursor = stringValue(row, "nextCursor")
		if cursor == "" {
			return out, nil
		}
		if seen[cursor] {
			return nil, errDualTurnUncertain
		}
		seen[cursor] = true
	}
	return nil, errDualTurnUncertain
}

// Reconcile actual persistent UserMessage.clientId + exact body hash and the
// native turn status. The released server may support items/list only after
// the first turn materializes. A missing or ambiguous item never authorizes
// resend. Fallback uses bounded, paged full per-turn items, not thread/read all.
func reconcileDualTurn(ctx context.Context, rpc *codexRPC, record *dualTurnRecord) (string, string, error) {
	turns, err := dualPaged(ctx, rpc, "thread/turns/list", record.ThreadID, "", map[string]any{"itemsView": "notLoaded", "sortDirection": "desc"})
	if err != nil {
		return "", "", err
	}
	items, err := dualPaged(ctx, rpc, "thread/items/list", record.ThreadID, record.TurnID, map[string]any{"sortDirection": "desc"})
	if err != nil {
		turns, err = dualPaged(ctx, rpc, "thread/turns/list", record.ThreadID, "", map[string]any{"itemsView": "full", "sortDirection": "desc"})
		if err != nil {
			return "", "", err
		}
		items = nil
		for _, t := range turns {
			if stringValue(t, "itemsView") != "full" {
				return "", "", errDualTurnUncertain
			}
			for _, item := range mapSlice(t, "items") {
				items = append(items, map[string]any{"item": item, "turnId": stringValue(t, "id")})
			}
		}
	}
	var turnID string
	matches := 0
	for _, entry := range items {
		item := mapValue(entry, "item")
		if stringValue(item, "type") != "userMessage" || stringValue(item, "clientId") != record.ClientID {
			continue
		}
		content := mapSlice(item, "content")
		if len(content) != 1 || stringValue(content[0], "type") != "text" || promptHash(stringValue(content[0], "text")) != record.PromptHash {
			return "", "", errDualTurnUncertain
		}
		matches++
		turnID = stringValue(entry, "turnId")
	}
	if matches != 1 || turnID == "" || record.TurnID != "" && record.TurnID != turnID {
		return "", "", errDualTurnUncertain
	}
	for _, t := range turns {
		if stringValue(t, "id") == turnID {
			status := stringValue(t, "status")
			if status == "completed" || status == "failed" || status == "interrupted" {
				return turnID, status, nil
			}
			return turnID, status, errDualTurnUncertain
		}
	}
	return "", "", errDualTurnUncertain
}

func dualUsageEvent(usage map[string]any) map[string]any {
	out := map[string]any{}
	for native, legacy := range map[string]string{"inputTokens": "input_tokens", "cachedInputTokens": "cached_input_tokens", "cacheWriteInputTokens": "cache_write_input_tokens", "outputTokens": "output_tokens", "reasoningOutputTokens": "reasoning_output_tokens"} {
		if v, ok := usage[native]; ok {
			out[legacy] = v
		}
	}
	return out
}

func runDualCodexTurn(ctx context.Context, exe, dir string, args, env []string, profile dispatchProfile, prompt string, readOnly bool, session dispatchSession, stdout, stderr io.Writer) (native string, resultErr error) {
	processCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	cmd := exec.CommandContext(processCtx, exe, args...)
	configureDispatchProcess(cmd)
	if dispatchChildCleanupSupported {
		configureDispatchCompletionProcess(cmd)
	}
	cmd.Dir, cmd.Env, cmd.Stderr = dir, env, stderr
	cmd.WaitDelay = dispatchCompletionGrace + 5*time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	reader, pipeWriter, err := os.Pipe()
	if err != nil {
		return "", err
	}
	cmd.Stdout = pipeWriter
	if err = cmd.Start(); err != nil {
		_ = reader.Close()
		_ = pipeWriter.Close()
		return "", err
	}
	_ = pipeWriter.Close()
	defer reader.Close()
	cancellationDone := make(chan struct{})
	defer close(cancellationDone)
	go func() {
		select {
		case <-cancellationDone:
			return
		case <-ctx.Done():
		}
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-cancellationDone:
			return
		case <-timer.C:
			_ = in.Close()
			cancel()
		}
	}()
	pid := cmd.Process.Pid
	stamp, _ := processStamp(pid)
	var children []trackedProcess
	trackStop := make(chan struct{})
	trackDone := make(chan struct{})
	go func() {
		defer close(trackDone)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-trackStop:
				children = dispatchCompletionChildren(pid, stamp, children)
				return
			case <-ticker.C:
				children = dispatchCompletionChildren(pid, stamp, children)
			}
		}
	}()
	untrack := hostTrackerFrom(ctx).add(cmd.Process.Pid)
	defer untrack()
	messages := make(chan map[string]any)
	done := make(chan struct{})
	go func() {
		defer close(messages)
		sc := bufio.NewScanner(reader)
		sc.Buffer(make([]byte, 64<<10), 8<<20)
		for sc.Scan() {
			var row map[string]any
			if stdjson.Unmarshal(sc.Bytes(), &row) != nil {
				continue
			}
			select {
			case messages <- row:
			case <-done:
			}
		}
	}()
	defer func() {
		// Closing stdin requests ordinary app-server shutdown. A completed
		// turn is not proof that its process exited. Do not kill a live
		// host after a short arbitrary timer or swallow process failure.
		close(done)
		_ = in.Close()
		close(trackStop)
		<-trackDone
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		cancelSignal := ctx.Done()
		for {
			select {
			case waitErr := <-exited:
				if dispatchChildCleanupSupported && dispatchCompletionLeaderGone(pid) {
					stopDispatchCompletionChildren(pid, stamp, children)
				}
				_ = reader.Close()
				for range messages {
				}
				if resultErr == nil && waitErr != nil {
					resultErr = errors.Join(errHostCompletionStalled, waitErr)
					native = ""
				}
				return
			case <-cancelSignal:
				cancelSignal = nil
				cancel()
			case <-ticker.C:
				children = dispatchCompletionChildren(pid, stamp, children)
				if dispatchChildCleanupSupported && dispatchCompletionLeaderGone(pid) {
					stopDispatchCompletionChildren(pid, stamp, children)
				}
			}
		}
	}()
	rpc := codexRPC{stdin: in, messages: messages}
	init := map[string]any{"clientInfo": map[string]string{"name": "slate-dual-dispatch", "version": "1.0"}, "capabilities": map[string]any{"experimentalApi": true, "explicitGatewayOauth": true}}
	if _, err = dualRPCRead(ctx, &rpc, "initialize", init); err != nil {
		return "", err
	}
	if err = rpc.send(map[string]any{"method": "initialized"}); err != nil {
		return "", err
	}
	prior, err := session.priorThread()
	if err != nil {
		return "", err
	}
	last, err := lastDualTurn(session)
	if err != nil {
		return "", err
	}
	if last != nil {
		if prior != "" && prior != last.ThreadID {
			return "", errDualTurnUncertain
		}
		prior = last.ThreadID
	}
	// Existing native identity is mandatory; never silently open a fresh
	// conversation after an uncertain send or a missing materialized rollout.
	if session.mustResume && prior == "" {
		return "", errDualTurnUncertain
	}
	sandboxMode, policyType := "workspace-write", "workspaceWrite"
	if readOnly {
		sandboxMode, policyType = "read-only", "readOnly"
	}
	p := map[string]any{"cwd": dir, "model": profile.Model, "sandbox": sandboxMode, "approvalPolicy": "never"}
	method := "thread/start"
	if prior != "" {
		method = "thread/resume"
		p["threadId"] = prior
		p["excludeTurns"] = true
	} else {
		p["ephemeral"] = false
	}
	r, err := dualRPCRead(ctx, &rpc, method, p)
	if err != nil {
		if prior != "" {
			return "", errors.Join(errDualTurnUncertain, err)
		}
		return "", err
	}
	policy := mapValue(r, "sandbox")
	thread := stringValue(mapValue(r, "thread"), "id")
	if _, e := uuid.Parse(thread); e != nil || prior != "" && thread != prior || stringValue(r, "model") != profile.Model || policy["type"] != policyType || policy["networkAccess"] != false || r["approvalPolicy"] != "never" || !sameChatDirectory(stringValue(r, "cwd"), dir) {
		return "", errors.New("dual-session native host identity, model or permissions mismatch")
	}
	// A prior unconfirmed turn is read-only reconciled. Never imply the old
	// scoped receipt is valid on a new lease or automatically resend its body.
	if last != nil && last.State != "terminal" {
		id, status, e := reconcileDualTurn(ctx, &rpc, last)
		if e != nil {
			return "", errors.Join(errDualTurnUncertain, e)
		}
		last.TurnID = id
		last.Terminal = status
		last.State = "terminal"
		last.Recovered = true
		if e = updateDualTurn(session, last); e != nil {
			return "", e
		}
		if e = session.rememberThread(thread); e != nil {
			return "", e
		}
		if last.Anchor != nil {
			session.commitSentPrompt(last.Anchor, "codex", thread)
		}
		return "", errDualTurnReconciled
	}
	// Persist the mutation intent before turn/start is ever written.
	record, err := beginDualTurn(session, thread, prompt)
	if err != nil {
		return "", err
	}
	if err = session.rememberThread(thread); err != nil {
		return "", err
	}
	codexChatRecord(stdout, map[string]any{"type": "thread.started", "thread_id": thread})
	turnParams := map[string]any{"threadId": thread, "clientUserMessageId": record.ClientID, "input": []any{map[string]any{"type": "text", "text": prompt}}, "approvalPolicy": "never"}
	if profile.Effort != "" {
		turnParams["effort"] = profile.Effort
	}
	req, err := rpc.request("turn/start", turnParams)
	if err != nil {
		return "", errors.Join(errDualTurnUncertain, err)
	}
	var early []map[string]any
	size := 0
	r, err = rpc.response(ctx, req, func(row map[string]any) {
		if stringValue(mapValue(row, "params"), "threadId") != thread {
			return
		}
		b, _ := stdjson.Marshal(row)
		size += len(b)
		if len(early) < 128 && size <= 8<<20 {
			early = append(early, row)
		}
	})
	if err != nil || len(early) >= 128 || size > 8<<20 {
		return "", errors.Join(errDualTurnUncertain, err)
	}
	turnID := stringValue(mapValue(r, "turn"), "id")
	if _, e := uuid.Parse(turnID); e != nil {
		return "", errDualTurnUncertain
	}
	record.TurnID = turnID
	record.State = "accepted"
	if err = updateDualTurn(session, record); err != nil {
		return "", err
	}
	codexChatRecord(stdout, map[string]any{"type": "turn.started"})
	started, finished := map[string]bool{}, map[string]bool{}
	terminal := ""
	handle := func(row map[string]any) error {
		q := mapValue(row, "params")
		if stringValue(q, "threadId") != thread {
			return nil
		}
		m := stringValue(row, "method")
		if m == "turn/completed" {
			t := mapValue(q, "turn")
			if stringValue(t, "id") == turnID {
				terminal = stringValue(t, "status")
			}
			return nil
		}
		if stringValue(q, "turnId") != turnID {
			return nil
		}
		switch m {
		case "item/started", "item/completed":
			item := mapValue(q, "item")
			id := stringValue(item, "id")
			if id == "" {
				return nil
			}
			if stringValue(item, "type") == "userMessage" {
				if stringValue(item, "clientId") == record.ClientID && record.State == "accepted" {
					content := mapSlice(item, "content")
					if len(content) != 1 || promptHash(stringValue(content[0], "text")) != record.PromptHash {
						return errDualTurnUncertain
					}
					record.State = "consumed"
					return updateDualTurn(session, record)
				}
				return nil
			}
			if m == "item/started" {
				if started[id] || finished[id] {
					return nil
				}
				started[id] = true
			} else {
				if finished[id] {
					return nil
				}
				finished[id] = true
			}
			codexChatRecord(stdout, map[string]any{"type": strings.ReplaceAll(m, "/", "."), "item": codexChatItem(item)})

		}
		return nil
	}
	for _, row := range early {
		if err = handle(row); err != nil {
			return "", err
		}
	}
	var stopping <-chan time.Time
	ctxDone := ctx.Done()
	for terminal == "" {
		select {
		case <-ctxDone:
			ctxDone = nil
			_, _ = rpc.request("turn/interrupt", map[string]any{"threadId": thread, "turnId": turnID})
			stopping = time.After(3 * time.Second)
		case <-stopping:
			return "", errors.Join(errDualTurnUncertain, ctx.Err())
		case row, ok := <-messages:
			if !ok {
				return "", errDualTurnUncertain
			}
			if err = rpc.rejectServerRequest(row); err != nil {
				return "", err
			}
			if row["id"] == nil {
				if err = handle(row); err != nil {
					return "", err
				}
			}
		}
	}
	// Actual persisted item and native terminal status must match the live
	// terminal event before either acknowledging the context or using MCP.
	verify, cancelVerify := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelVerify()
	id, status, err := reconcileDualTurn(verify, &rpc, record)
	if err != nil || id != turnID || status != terminal {
		return "", errors.Join(errDualTurnUncertain, err)
	}
	record.State = "terminal"
	record.Terminal = status
	if err = updateDualTurn(session, record); err != nil {
		return "", err
	}
	if status != "completed" || ctx.Err() != nil {
		return "", errors.Join(errHostReported, ctx.Err())
	}
	codexChatRecord(stdout, map[string]any{"type": "turn.completed", "usage": map[string]any{}})
	return thread, nil
}
