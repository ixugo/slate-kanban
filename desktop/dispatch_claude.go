package desktop

import (
	"bytes"
	"encoding/json/v2"
)

// Claude emits NDJSON. Keep only the final result envelope independently of
// the rolling terminal and stdout buffers. Never promote an assistant fragment.
type claudeDispatchResult struct {
	Type      string  `json:"type"`
	IsError   bool    `json:"is_error"`
	Result    *string `json:"result"`
	SessionID string  `json:"session_id"`
	Subtype   string  `json:"subtype"`
}

type claudeDispatchStream struct {
	pending            []byte
	discard            bool
	envelope           *claudeDispatchResult
	status             string
	initializedSession string
}

func (s *claudeDispatchStream) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, found := bytes.Cut(p, []byte{'\n'})
		if !s.discard && len(s.pending)+len(line) <= 1<<20 {
			s.pending = append(s.pending, line...)
		} else {
			s.discard = true
		}
		if !found {
			break
		}
		s.flush()
		p = rest
	}
	return n, nil
}

func (s *claudeDispatchStream) flush() {
	line := bytes.TrimSpace(s.pending)
	s.pending = s.pending[:0]
	if s.discard {
		s.discard = false
		if s.envelope == nil {
			s.status = "oversized_line"
		}
		return
	}
	if len(line) == 0 {
		return
	}
	var row claudeDispatchResult
	if json.Unmarshal(line, &row) != nil {
		if s.envelope == nil {
			s.status = "invalid_json"
		}
		return
	}
	if row.Type == "system" && row.Subtype == "init" && row.SessionID != "" {
		s.initializedSession = row.SessionID
	}
	if row.Type != "result" && (row.Type != "" || (row.Result == nil && !row.IsError)) {
		return
	}
	s.envelope = &row
	switch {
	case row.IsError:
		s.status = "error"
	case row.Result == nil || *row.Result == "":
		s.status = "empty"
	default:
		s.status = "result"
	}
}
