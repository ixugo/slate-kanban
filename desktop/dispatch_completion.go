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
const dispatchCompletionExitGrace = 4 * time.Second

type dispatchHostCompletion struct {
	expectedID string
	result     *mcpapi.ResultTool
	terminal   chan struct{}
	valid      atomic.Bool
}

func newDispatchCompletion(id string, result *mcpapi.ResultTool) *dispatchHostCompletion {
	return &dispatchHostCompletion{expectedID: id, result: result, terminal: make(chan struct{}, 1)}
}

// Only a complete, native Claude success envelope matching the CLI's explicit
// session ID can start cleanup. The native result text is optional in the
// official SDK; the staged MCP receipt, not the text, supplies the result.
// A textual end_turn, assistant message, legacy
// envelope, missing is_error, or MCP acceptance alone is not completion.
func (c *dispatchHostCompletion) observe(line []byte) {
	var row struct {
		Type           string `json:"type"`
		Subtype        string `json:"subtype"`
		SessionID      string `json:"session_id"`
		IsError        *bool  `json:"is_error"`
		TerminalReason string `json:"terminal_reason"`
	}
	_, accepted := c.result.Accepted()
	valid := accepted && json.Unmarshal(line, &row) == nil && row.Type == "result" && row.Subtype == "success" && row.SessionID == c.expectedID && row.IsError != nil && !*row.IsError && (row.TerminalReason == "" || row.TerminalReason == "completed")
	c.valid.Store(valid)
	if valid {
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
	if !c.valid.Load() {
		freezeDispatchCompletionLeader(cmd)
		refresh()
		cleaned := stopDispatchCompletionChildren(pid, stamp, children)
		_ = cmd.Process.Kill()
		return errors.Join(errHostTerminalUnconfirmed, <-done), cleaned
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
		// Stop remaining known children before forcing this invocation's own
		// leader to exit. Even if pipes remain, WaitDelay bounds drainage.
		freezeDispatchCompletionLeader(cmd)
		refresh()
		cleaned += stopDispatchCompletionChildren(pid, stamp, children)
		_ = cmd.Process.Kill()
		return errors.Join(errHostCompletionStalled, <-done), cleaned
	}
}
