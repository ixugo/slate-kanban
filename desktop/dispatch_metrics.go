package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Metrics contain no prompts, transcript, command arguments, or credentials.
// A finished host run is not equivalent to a shipped task.
const dispatchMetricsLimit = 5000

type dispatchMetric struct {
	FailureCode string                 `json:"failure_code,omitempty"`
	Process     *dispatchProcessMetric `json:"process,omitempty"`
	BoardID     int64                  `json:"board_id"`
	CardID      int64                  `json:"card_id"`
	Phase       string                 `json:"phase"`
	Host        string                 `json:"host"`
	Model       string                 `json:"model"`
	State       string                 `json:"state"`
	Outcome     string                 `json:"outcome,omitempty"`
	StartedAt   time.Time              `json:"started_at"`
	DurationMS  int64                  `json:"duration_ms"`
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

// Diagnostics are limited to counters and fixed codes. Never persist CLI output,
// prompt contents, session identifiers, or arbitrary error strings.
type dispatchProcessMetric struct {
	Envelope    string `json:"envelope,omitempty"`
	Started     bool   `json:"started"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	StdoutBytes int64  `json:"stdout_bytes"`
	StderrBytes int64  `json:"stderr_bytes"`
	Persistent  bool   `json:"persistent"`
}

func dispatchFailureCode(err error) string {
	switch {
	case err == nil:
		return ""
	case isLocalMCPFault(err):
		return "mcp_result_timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errHostNodeUnavailable):
		return "node_unavailable"
	case errors.Is(err, errHostUnavailable):
		return "host_unavailable"
	case errors.Is(err, errProviderBackoff):
		return "provider_backoff"
	case errors.Is(err, errHostConnectivity):
		return "connectivity"
	case errors.Is(err, errHostStart):
		return "start_failed"
	case errors.Is(err, errHostExit):
		return "nonzero_exit"
	case errors.Is(err, errHostReported):
		return "provider_error"
	case errors.Is(err, errEnvelope):
		return "invalid_envelope"
	case errors.Is(err, errReceiptSize):
		return "receipt_too_large"
	case errors.Is(err, errReceiptFields):
		return "invalid_fields"
	case errors.Is(err, errMissingReceipt):
		return "missing_receipt"
	case errors.Is(err, errDualToolCompatibility):
		return "dual_tool_compatibility"
	case errors.Is(err, errHostRunFailed):
		return "host_failed"
	case errors.Is(err, errReviewFeedbackUnconfirmed):
		return "review_feedback_unconfirmed"
	case errors.Is(err, errDevelopmentGitHandoff):
		return "git_handoff_rejected"
	case errors.Is(err, errUnconfirmedRun):
		return "invalid_receipt"
	default:
		return "dispatch_error"
	}
}
