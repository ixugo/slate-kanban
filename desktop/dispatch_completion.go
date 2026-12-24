package desktop

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"time"

	"slate-kanban/internal/web/mcpapi"
)

// An accepted receipt may precede normal shutdown work. This interval is
// diagnostic only, not a deadline for killing the CLI or its active children.
const dispatchCompletionGrace = 20 * time.Second

// Internal override for accelerated isolated process fixtures.
type dispatchCompletionGraceKey struct{}

type dispatchHostCompletion struct {
	stopTools func()
	result    *mcpapi.ResultTool
}

func newDispatchCompletion(result *mcpapi.ResultTool, stopTools func()) *dispatchHostCompletion {
	return &dispatchHostCompletion{result: result, stopTools: stopTools}
}

// Structured completion requires an accepted scoped MCP receipt and a
// successful OS process exit. No native text, silence, or elapsed time after
// acceptance is evidence that a live CLI has finished. The caller's real
// execution deadline/cancellation still bounds the invocation. Only after
// the OS proves the leader has exited may verified orphaned descendants
// retaining pipes be cleared.
func (c *dispatchHostCompletion) wait(ctx context.Context, cmd *exec.Cmd) (error, int) {
	pid := cmd.Process.Pid
	stamp, _ := processStamp(pid)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var children []trackedProcess
	var cleaned int
	refresh := func() {
		if dispatchChildCleanupSupported {
			children = dispatchCompletionChildren(pid, stamp, children)
		}
	}
	refresh()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	acceptedSignal := c.result.AcceptedSignal()
	var notice *time.Timer
	var noticeC <-chan time.Time
	defer func() {
		if notice != nil {
			notice.Stop()
		}
	}()
	cleanedAfterExit := false
	for {
		select {
		case err := <-done:
			if errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil {
				return errors.Join(errHostOutputPipes, err), cleaned
			}
			if _, accepted := c.result.Accepted(); accepted && err != nil && ctx.Err() == nil {
				return errors.Join(errHostCompletionStalled, err), cleaned
			}
			return err, cleaned
		case <-ctx.Done():
			return <-done, cleaned
		case <-acceptedSignal:
			acceptedSignal = nil
			grace := dispatchCompletionGrace
			if v, ok := ctx.Value(dispatchCompletionGraceKey{}).(time.Duration); ok && v > 0 {
				grace = v
			}
			notice = time.NewTimer(grace)
			noticeC = notice.C
		case <-noticeC:
			noticeC = nil
			slog.Info("MCP receipt accepted; waiting for confirmed native process exit")
		case <-ticker.C:
			refresh()
			if !cleanedAfterExit && dispatchChildCleanupSupported && dispatchCompletionLeaderGone(pid) {
				cleanedAfterExit = true
				// The process no longer uses its MCP endpoint. This is not
				// inferred from stdout, receipt acceptance or inactivity.
				if c.stopTools != nil {
					go c.stopTools()
				}
				cleaned += stopDispatchCompletionChildren(pid, stamp, children)
			}
		}
	}
}
