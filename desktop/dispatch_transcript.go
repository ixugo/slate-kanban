package desktop

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
)

const (
	dispatchTranscriptRuns  = 48
	dispatchTranscriptBytes = 64 << 10
)

type dispatchTranscriptKey struct{ board, card int64 }

type dispatchTranscriptRun struct {
	ID        uint64 `json:"id"`
	Phase     string `json:"phase"`
	Host      string `json:"host"`
	State     string `json:"state"`
	Truncated bool   `json:"truncated"`
}

type dispatchTranscriptView struct {
	Runs        []dispatchTranscriptRun `json:"runs"`
	RunID       uint64                  `json:"run_id"`
	Text        string                  `json:"text"`
	Diagnostics string                  `json:"diagnostics,omitempty"`
}

// dispatchTranscripts keeps a rolling history in the desktop process only.
// The private desktop bridge is its sole reader.
type dispatchTranscripts struct {
	mu          sync.Mutex
	next        uint64
	runs        []*dispatchTranscript
	metricsFile string
	metrics     []dispatchMetric
}

type dispatchTranscript struct {
	store       *dispatchTranscripts
	key         dispatchTranscriptKey
	run         dispatchTranscriptRun
	buf         bytes.Buffer
	diagnostics bytes.Buffer
	metric      dispatchMetric
}

type dispatchTranscriptContextKey struct{}

func (s *dispatchTranscripts) start(ctx context.Context, key dispatchTranscriptKey, phase, host string, models ...string) (context.Context, func(error)) {
	if s == nil {
		return ctx, func(error) {}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.runs) == dispatchTranscriptRuns {
		index := 0
		for index < len(s.runs) && s.runs[index].run.State == "running" {
			index++
		}
		if index == len(s.runs) {
			return ctx, func(error) {}
		}
		copy(s.runs[index:], s.runs[index+1:])
		s.runs = s.runs[:len(s.runs)-1]
	}
	s.next++
	model := ""
	if len(models) > 0 {
		model = models[0]
	}
	entry := &dispatchTranscript{
		metric: dispatchMetric{BoardID: key.board, CardID: key.card, Phase: phase, Host: host, Model: model, StartedAt: time.Now()},
		store:  s, key: key,
		run: dispatchTranscriptRun{ID: s.next, Phase: phase, Host: host, State: "running"},
	}
	s.runs = append(s.runs, entry)
	return context.WithValue(ctx, dispatchTranscriptContextKey{}, entry), entry.finish
}

func (e *dispatchTranscript) finish(err error) {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	if e.run.State != "running" {
		return
	}
	switch {
	case err == nil:
		e.run.State = "finished"
	case errors.Is(err, context.Canceled):
		e.run.State = "canceled"
	default:
		e.run.State = "failed"
	}
	e.metric.State = e.run.State
	e.metric.DurationMS = time.Since(e.metric.StartedAt).Milliseconds()
	e.store.recordMetric(e.metric)
}

func (e *dispatchTranscript) Write(p []byte) (int, error) {
	return e.writeBounded(&e.buf, p)
}

func (e *dispatchTranscript) writeBounded(buf *bytes.Buffer, p []byte) (int, error) {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	n := len(p)
	if excess := buf.Len() + n - dispatchTranscriptBytes; excess > 0 {
		e.run.Truncated = true
		if n >= dispatchTranscriptBytes {
			buf.Reset()
			p = p[n-dispatchTranscriptBytes:]
		} else {
			buf.Next(excess)
		}
	}
	_, _ = buf.Write(p)
	return n, nil
}

func (s *dispatchTranscripts) view(key dispatchTranscriptKey, runID uint64) dispatchTranscriptView {
	s.mu.Lock()
	defer s.mu.Unlock()
	view := dispatchTranscriptView{Runs: []dispatchTranscriptRun{}}
	var newest, selected *dispatchTranscript
	for i := len(s.runs) - 1; i >= 0; i-- {
		entry := s.runs[i]
		if entry.key != key {
			continue
		}
		if newest == nil {
			newest = entry
		}
		view.Runs = append(view.Runs, entry.run)
		if entry.run.ID == runID {
			selected = entry
		}
	}
	if selected == nil {
		selected = newest
	}
	if selected != nil {
		view.RunID = selected.run.ID
		view.Text = strings.ToValidUTF8(selected.buf.String(), "�")
		view.Diagnostics = strings.ToValidUTF8(selected.diagnostics.String(), "�")
	}
	return view
}

func mirrorDispatchOutput(ctx context.Context, writer io.Writer) io.Writer {
	if entry, ok := ctx.Value(dispatchTranscriptContextKey{}).(*dispatchTranscript); ok {
		return io.MultiWriter(writer, entry)
	}
	return writer
}

// Store the actual structured receipt outcome, not the model's free-form text.
func recordDispatchOutcome(ctx context.Context, outcome string) {
	if entry, ok := ctx.Value(dispatchTranscriptContextKey{}).(*dispatchTranscript); ok {
		entry.store.mu.Lock()
		defer entry.store.mu.Unlock()
		switch outcome {
		case "ready", "reported", "passed", "approved", "failed", "waiting", "error", "blocked", "done", "rework":
			entry.metric.Outcome = outcome
		}
	}
}
