package desktop

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os/exec"
	"sync/atomic"
	"time"

	"slate-kanban/internal/web/mcpapi"
)

const dispatchCompletionGrace = 2 * time.Second

// A trusted terminal envelope may arrive before the CLI flushes its own
// transcript and performs other shutdown work. Keep cleanup bounded without
// killing an otherwise successful leader during this final local work.
const dispatchCompletionExitGrace = 20 * time.Second

type dispatchHostCompletion struct {
	expectedID    string
	stopTools     func()
	result        *mcpapi.ResultTool
	review        bool
	fallbackValid atomic.Bool
	terminal      chan struct{}
	valid         atomic.Bool
}

func newDispatchCompletion(id string, result *mcpapi.ResultTool, review bool, stopTools func()) *dispatchHostCompletion {
	return &dispatchHostCompletion{expectedID: id, result: result, review: review, stopTools: stopTools, terminal: make(chan struct{}, 1)}
}

// A native terminal result is independent of receipt acceptance: stdout
// must never wait on an in-flight MCP validation or its transport lock.
// A successful exit and strict structured receipt are still required for
// handoff. Only the exact native envelope for this invocation may close its
// private MCP endpoint and start the bounded exit grace; prose is never enough.
func (c *dispatchHostCompletion) observe(line []byte) {
	var row struct {
		Type           string  `json:"type"`
		Subtype        string  `json:"subtype"`
		SessionID      string  `json:"session_id"`
		IsError        *bool   `json:"is_error"`
		TerminalReason string  `json:"terminal_reason"`
		Result         *string `json:"result"`
	}
	native := json.Unmarshal(line, &row) == nil && row.Type == "result" && row.SessionID == c.expectedID && row.IsError != nil
	valid := native && row.Subtype == "success" && !*row.IsError && (row.TerminalReason == "" || row.TerminalReason == "completed")
	c.valid.Store(valid)
	fallbackValid := false
	if valid && row.Result != nil {
		_, err := parseStructuredReceipt([]byte(*row.Result), c.review)
		fallbackValid = err == nil
	}
	c.fallbackValid.Store(fallbackValid)
	if native {
		c.result.Seal()
		// A client may keep its MCP connection open after reporting the
		// final result. Closing only this per-run loopback endpoint lets it
		// exit naturally; it neither accepts nor commits any tool result.
		if c.stopTools != nil {
			go c.stopTools()
		}
		select {
		case c.terminal <- struct{}{}:
		default:
		}
	}
}

// WaitDelay alone starts only when the leader exits or the context expires.
// Stop only proven descendants in the independently-created process group
// after a trusted completion signal. The leader must still report exit 0;
// never convert cancellation or forced leader termination into success.
func (c *dispatchHostCompletion) wait(ctx context.Context, cmd *exec.Cmd) (error, int) {
	pid := cmd.Process.Pid
	stamp, _ := processStamp(pid)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	// Retain only currently observed and previously verified live children.
	// When an exited leader left its stdout/stderr open, these identities let
	// us close inherited pipes without scanning or killing an unknown group.
	var children []trackedProcess
	refresh := func() {
		children = dispatchCompletionChildren(pid, stamp, children)
	}
	refresh()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
waiting:
	for {
		select {
		case err := <-done:
			return err, 0
		case <-ctx.Done():
			return <-done, 0
		case <-ticker.C:
			refresh()
		case <-c.terminal:
			break waiting
		}
	}
	refresh()
	timer := time.NewTimer(dispatchCompletionGrace)
	defer timer.Stop()
	select {
	case err := <-done:
		return err, 0
	case <-ctx.Done():
		return <-done, 0
	case <-timer.C:
	}
	if ctx.Err() != nil {
		return <-done, 0
	}
	_, accepted := c.result.Accepted()
	if !c.valid.Load() || (!accepted && !c.fallbackValid.Load()) {
		refresh()
		cleaned := stopDispatchCompletionChildren(pid, stamp, children)
		_ = cmd.Process.Kill()
		// Native failure or empty output without an accepted receipt is a
		// different fault; never imply a submission occurred.
		cause := errHostNativeResultMissing
		if accepted {
			cause = errHostTerminalUnconfirmed
		}
		return errors.Join(cause, <-done), cleaned
	}
	refresh()
	cleaned := stopDispatchCompletionChildren(pid, stamp, children)
	timer.Reset(dispatchCompletionExitGrace)
	select {
	case err := <-done:
		if err != nil || !c.valid.Load() {
			return errors.Join(errHostCompletionStalled, err), cleaned
		}
		return nil, cleaned
	case <-ctx.Done():
		return <-done, cleaned
	case <-timer.C:
		// Stop remaining verified children before terminating this invocation's
		// own leader. Never STOP the leader or treat its termination as success.
		// Even if pipes remain, WaitDelay bounds drainage.
		refresh()
		cleaned += stopDispatchCompletionChildren(pid, stamp, children)
		_ = cmd.Process.Kill()
		return errors.Join(errHostCompletionStalled, <-done), cleaned
	}
}
