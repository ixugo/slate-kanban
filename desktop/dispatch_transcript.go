package desktop

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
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
	Runs  []dispatchTranscriptRun `json:"runs"`
	RunID uint64                  `json:"run_id"`
	Text  string                  `json:"text"`
}

// dispatchTranscripts keeps a rolling history in the desktop process only.
// The private desktop bridge is its sole reader.
type dispatchTranscripts struct {
	mu   sync.Mutex
	next uint64
	runs []*dispatchTranscript
}

type dispatchTranscript struct {
	store *dispatchTranscripts
	key   dispatchTranscriptKey
	run   dispatchTranscriptRun
	buf   bytes.Buffer
}

type dispatchTranscriptContextKey struct{}

func (s *dispatchTranscripts) start(ctx context.Context, key dispatchTranscriptKey, phase, host string) (context.Context, func(error)) {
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
	entry := &dispatchTranscript{
		store: s, key: key,
		run: dispatchTranscriptRun{ID: s.next, Phase: phase, Host: host, State: "running"},
	}
	s.runs = append(s.runs, entry)
	return context.WithValue(ctx, dispatchTranscriptContextKey{}, entry), entry.finish
}

func (e *dispatchTranscript) finish(err error) {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	switch {
	case err == nil:
		e.run.State = "finished"
	case errors.Is(err, context.Canceled):
		e.run.State = "canceled"
	default:
		e.run.State = "failed"
	}
}

func (e *dispatchTranscript) Write(p []byte) (int, error) {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	n := len(p)
	if excess := e.buf.Len() + n - dispatchTranscriptBytes; excess > 0 {
		e.run.Truncated = true
		if n >= dispatchTranscriptBytes {
			e.buf.Reset()
			p = p[n-dispatchTranscriptBytes:]
		} else {
			e.buf.Next(excess)
		}
	}
	_, _ = e.buf.Write(p)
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
	}
	return view
}

func mirrorDispatchOutput(ctx context.Context, writer io.Writer) io.Writer {
	if entry, ok := ctx.Value(dispatchTranscriptContextKey{}).(*dispatchTranscript); ok {
		return io.MultiWriter(writer, entry)
	}
	return writer
}
