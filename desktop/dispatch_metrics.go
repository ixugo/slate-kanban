package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Metrics contain no prompts, transcript, command arguments, or credentials.
// A finished host run is not equivalent to a shipped task.
const dispatchMetricsLimit = 5000

type dispatchMetric struct {
	BoardID    int64     `json:"board_id"`
	CardID     int64     `json:"card_id"`
	Phase      string    `json:"phase"`
	Host       string    `json:"host"`
	Model      string    `json:"model"`
	State      string    `json:"state"`
	Outcome    string    `json:"outcome,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	DurationMS int64     `json:"duration_ms"`
}

func (s *dispatchTranscripts) initMetrics(path string) {
	s.metricsFile = path
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() > 8<<20 {
		return
	}
	var rows []dispatchMetric
	if json.NewDecoder(f).Decode(&rows) == nil {
		if len(rows) > dispatchMetricsLimit {
			rows = rows[len(rows)-dispatchMetricsLimit:]
		}
		s.metrics = rows
	}
}

func (s *dispatchTranscripts) metricsSnapshot() []dispatchMetric {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(append([]dispatchMetric{}, s.metrics...))
}

// Called under the transcript mutex exactly once after a host attempt.
func (s *dispatchTranscripts) recordMetric(row dispatchMetric) {
	if s.metricsFile == "" {
		return
	}
	s.metrics = append(s.metrics, row)
	if len(s.metrics) > dispatchMetricsLimit {
		s.metrics = s.metrics[len(s.metrics)-dispatchMetricsLimit:]
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.metricsFile), ".dispatch-metrics-")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(s.metrics)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		_ = os.Rename(tmp.Name(), s.metricsFile)
	}
}
