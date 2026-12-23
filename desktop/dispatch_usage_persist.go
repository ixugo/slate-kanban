package desktop

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"slate-kanban/internal/core/kanban"
)

// Independent of the bounded transcript buffer: every actual CLI attempt has
// its own ledger identity, including preparation, retries and failed receipts.
type dispatchUsageScope struct {
	core  kanban.Core
	key   dispatchTranscriptKey
	phase string
}
type dispatchUsageContextKey struct{}

func withDispatchUsage(ctx context.Context, core kanban.Core, key dispatchTranscriptKey, phase string) context.Context {
	if key.board <= 0 || key.card <= 0 {
		return ctx
	}
	return context.WithValue(ctx, dispatchUsageContextKey{}, dispatchUsageScope{core, key, phase})
}

func meteredDispatchOutput(ctx context.Context, out io.Writer, profile dispatchProfile, tools []string) (io.Writer, func()) {
	scope, ok := ctx.Value(dispatchUsageContextKey{}).(dispatchUsageScope)
	if !ok {
		return out, func() {}
	}
	run := kanban.TokenUsageRun{ID: uuid.NewString(), BoardID: scope.key.board, CardID: scope.key.card, Phase: scope.phase, Host: profile.Host, Model: profile.Model, StartedAt: time.Now().UTC()}
	// Telemetry errors never affect stdout or the task outcome. Persist each
	// new provider snapshot with a short independent deadline; canceled host
	// contexts must not discard usage already received.
	var mu sync.Mutex
	var warned bool
	write := func(usage kanban.TokenUsage) {
		mu.Lock()
		defer mu.Unlock()
		run.TokenUsage = usage
		run.Revision++
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		if err := scope.core.RecordTokenUsage(saveCtx, &run); err != nil && !warned {
			warned = true
			slog.Warn("无法保存任务 Token 用量", "board_id", scope.key.board, "card_id", scope.key.card, "phase", scope.phase)
		}
	}
	write(kanban.TokenUsage{})
	collector := newDispatchUsageCollector(profile.Host, write, tools...)
	return io.MultiWriter(out, collector), func() { write(collector.Finish()) }
}
