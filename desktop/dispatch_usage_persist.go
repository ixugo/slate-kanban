package desktop

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"slate-kanban/internal/core/kanban"
)

// Independent of the bounded transcript buffer: every actual CLI attempt has
// its own ledger identity, including preparation, retries and failed receipts.
type dispatchUsageScope struct {
	core  dispatchUsageRecorder
	key   dispatchTranscriptKey
	phase string
}
type dispatchUsageContextKey struct{}
type dispatchUsageRecorder interface {
	RecordTokenUsage(context.Context, *kanban.TokenUsageRun) error
}

func withDispatchUsage(ctx context.Context, core dispatchCore, key dispatchTranscriptKey, phase string) context.Context {
	recorder, ok := core.(dispatchUsageRecorder)
	if !ok {
		return ctx
	}
	if key.board <= 0 || key.card <= 0 {
		return ctx
	}
	return context.WithValue(ctx, dispatchUsageContextKey{}, dispatchUsageScope{recorder, key, phase})
}

func meteredDispatchOutput(ctx context.Context, out io.Writer, profile dispatchProfile, tools []string, finalize ...func(kanban.TokenUsage) kanban.TokenUsage) (io.Writer, func()) {
	scope, ok := ctx.Value(dispatchUsageContextKey{}).(dispatchUsageScope)
	if !ok {
		return out, func() {}
	}
	run := kanban.TokenUsageRun{ID: uuid.NewString(), BoardID: scope.key.board, CardID: scope.key.card, Phase: scope.phase, Host: profile.Host, Model: profile.Model, StartedAt: time.Now().UTC()}
	// Keep at most the latest snapshot pending. Slow or broken storage
	// cannot backpressure native stdout, and intermediate cumulative
	// snapshots need not all be written. Finish drains the final one.
	pending := make(chan kanban.TokenUsage, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var warned bool
		for usage := range pending {
			run.TokenUsage = usage
			run.Revision++
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			err := scope.core.RecordTokenUsage(saveCtx, &run)
			cancel()
			if err != nil && !warned {
				warned = true
				slog.Warn("无法保存任务 Token 用量", "board_id", scope.key.board, "card_id", scope.key.card, "phase", scope.phase)
			}
		}
	}()
	submit := func(usage kanban.TokenUsage) {
		select {
		case pending <- usage:
			return
		default:
		}
		select {
		case <-pending:
		default:
		}
		select {
		case pending <- usage:
		default:
		}
	}
	submit(kanban.TokenUsage{})
	collector := newDispatchUsageCollector(profile.Host, submit, tools...)
	return io.MultiWriter(out, collector), func() {
		usage := collector.Finish()
		for _, fn := range finalize {
			usage = fn(usage)
		}
		submit(usage)
		close(pending)
		<-done
	}

}
