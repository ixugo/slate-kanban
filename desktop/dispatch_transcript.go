package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	dispatchTranscriptRuns  = 48
	dispatchTranscriptBytes = 64 << 10
)

type dispatchTranscriptKey struct{ board, card int64 }

type transcriptSubscription struct {
	key        dispatchTranscriptKey
	statusOnly bool
}

type dispatchTranscriptRun struct {
	ID        uint64    `json:"id"`
	Phase     string    `json:"phase"`
	StartedAt time.Time `json:"started_at"`
	Effort    string    `json:"effort,omitempty"`
	Host      string    `json:"host"`
	State     string    `json:"state"`
	Truncated bool      `json:"truncated"`
}

type dispatchTranscriptView struct {
	Runs        []dispatchTranscriptRun `json:"runs"`
	RunID       uint64                  `json:"run_id"`
	Text        string                  `json:"text"`
	Diagnostics string                  `json:"diagnostics,omitempty"`
	Messages    []chatMessage           `json:"messages,omitempty"`
}

// dispatchTranscripts keeps a rolling history in the desktop process only.
// The desktop UI and local MCP holder can read the active run.
type dispatchTranscripts struct {
	mu          sync.Mutex
	listeners   map[chan struct{}]transcriptSubscription
	closed      bool
	next        uint64
	runs        []*dispatchTranscript
	metricsFile string
	metrics     []dispatchMetric
}

type dispatchTranscript struct {
	store           *dispatchTranscripts
	key             dispatchTranscriptKey
	run             dispatchTranscriptRun
	buf             bytes.Buffer
	diagnostics     bytes.Buffer
	metric          dispatchMetric
	messages        []dispatchDisplayMessage
	messageSequence uint64
	messageBytes    int
}

type dispatchTranscriptContextKey struct{}

func (s *dispatchTranscripts) start(ctx context.Context, key dispatchTranscriptKey, phase string, profile dispatchProfile) (context.Context, func(error)) {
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
		s.notify(s.runs[index].key, true)
		copy(s.runs[index:], s.runs[index+1:])
		s.runs = s.runs[:len(s.runs)-1]
	}
	s.next++
	now := time.Now()
	entry := &dispatchTranscript{
		metric: dispatchMetric{BoardID: key.board, CardID: key.card, Phase: phase, Host: profile.Host, Model: profile.Model, StartedAt: now},
		store:  s, key: key,
		run: dispatchTranscriptRun{ID: s.next, Phase: phase, Host: profile.Host, Effort: profile.Effort, StartedAt: now, State: "running"},
	}
	s.runs = append(s.runs, entry)
	s.notify(key, true)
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
	e.metric.FailureCode = dispatchFailureCode(err)
	e.metric.State = e.run.State
	e.metric.DurationMS = time.Since(e.metric.StartedAt).Milliseconds()
	e.store.recordMetric(e.metric)
	e.store.notify(e.key, true)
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
	e.store.notify(e.key, false)
	return n, nil
}

func (s *dispatchTranscripts) view(key dispatchTranscriptKey, runID uint64) dispatchTranscriptView {
	return s.snapshot(key, runID, false)
}

func (s *dispatchTranscripts) snapshot(key dispatchTranscriptKey, runID uint64, statusOnly bool) dispatchTranscriptView {
	s.mu.Lock()
	defer s.mu.Unlock()
	view := dispatchTranscriptView{Runs: []dispatchTranscriptRun{}}
	var newest, selected *dispatchTranscript
	for i := len(s.runs) - 1; i >= 0; i-- {
		entry := s.runs[i]
		if entry.key != key || (entry.run.Phase == "context" && entry.run.State == "finished" && entry.buf.Len() == 0) {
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
	if selected != nil && !statusOnly {
		view.RunID = selected.run.ID
		view.Text = strings.ToValidUTF8(selected.buf.String(), "�")
		view.Diagnostics = strings.ToValidUTF8(selected.diagnostics.String(), "�")
		for _, message := range selected.messages {
			view.Messages = append(view.Messages, message.chatMessage)
		}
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
		case "ready", "reported", "passed", "approved", "failed", "waiting", "error", "blocked", "done", "rework", outcomeContinue:
			entry.metric.Outcome = outcome
		}
	}
}

// Called under mu. A slow reader needs only the latest bounded view.
func (s *dispatchTranscripts) notify(key dispatchTranscriptKey, stateChanged bool) {
	for ch, watched := range s.listeners {
		if watched.key == key && (stateChanged || !watched.statusOnly) {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}

func (s *dispatchTranscripts) closeStreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for ch := range s.listeners {
		close(ch)
	}
	s.listeners = nil
}

func (s *dispatchTranscripts) stream(w http.ResponseWriter, r *http.Request, key dispatchTranscriptKey, runID uint64) {
	changed := make(chan struct{}, 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.listeners == nil {
		s.listeners = make(map[chan struct{}]transcriptSubscription)
	}
	statusOnly := r.URL.Query().Get("status_only") == "1"
	s.listeners[changed] = transcriptSubscription{key, statusOnly}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.listeners, changed); s.mu.Unlock() }()

	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	ctl := http.NewResponseController(w)
	var previous dispatchTranscriptView
	for {
		current := s.snapshot(key, runID, statusOnly)
		// Send a full snapshot on reconnect, phase change or buffer rollover.
		var frame any = current
		if previous.Runs != nil && previous.RunID == current.RunID && slices.Equal(previous.Runs, current.Runs) &&
			previous.Diagnostics == current.Diagnostics && slices.Equal(previous.Messages, current.Messages) && strings.HasPrefix(current.Text, previous.Text) {
			frame = current.Text[len(previous.Text):]
		}
		if enc.Encode(frame) != nil || ctl.Flush() != nil {
			return
		}
		previous = current
		select {
		case <-r.Context().Done():
			return
		case _, ok := <-changed:
			if !ok {
				return
			}
		}
	}
}
