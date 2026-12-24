package desktop

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"slate-kanban/internal/core/kanban"
)

// Prompt context is a projection only. Full comments remain in CardDetail
// for validation, workflow state, audit and direct comment-ID lookup.
type dispatchReportMeta struct {
	Marker      string                 `json:"desktop_marker"`
	Kind        string                 `json:"report_kind"`
	Round       int                    `json:"failed_review_round"`
	ReworkState string                 `json:"rework_state"`
	ReworkItems map[string]string      `json:"rework_items"`
	Decision    *kanban.DecisionAction `json:"decision"`
	Proof       string                 `json:"proof"`
	TestRuns    []string               `json:"test_runs"`
	Shots       *struct {
		Iteration   int   `json:"iteration"`
		Development int64 `json:"development"`
		Approved    bool  `json:"approved"`
		Deferred    bool  `json:"deferred"`
	} `json:"runtime_shots"`
}

func dispatchReportMetadata(c *kanban.Comment) (dispatchReportMeta, bool) {
	var m dispatchReportMeta
	if c.AuthorKind != string(kanban.ActorAgent) || c.Body == "" || c.Ext == "" {
		return m, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(c.Ext), &m) != nil || json.Unmarshal([]byte(c.Ext), &fields) != nil {
		return m, false
	}
	// Unknown metadata can encode obligations not understood here. Keep it.
	for key := range fields {
		switch key {
		case "desktop_marker", "report_kind", "failed_review_round", "rework_state", "rework_items", "decision", "proof", "dispatch_feedback", "test_runs", "runtime_shots", "description_sha256":
		default:
			return m, false
		}
	}
	return m, true
}
func (m dispatchReportMeta) development() bool {
	return m.Kind == "development_handoff" || m.Marker == completedDevelopment
}
func (m dispatchReportMeta) report() bool {
	return m.development() || m.Round > 0 || ((m.Kind == "" || m.Kind == "test_report") && m.Marker == "" && m.ReworkState == "" && m.Proof == "" && m.Decision == nil && m.Shots == nil && len(m.TestRuns) > 0)
}

// A fold pointer must form a forward, same-card chain of trusted reports
// to an existing active target. Missing or ambiguous data remains visible.
func dispatchArchiveTarget(c *kanban.Comment, rows map[int64]*kanban.Comment, meta map[int64]dispatchReportMeta) int64 {
	m, ok := meta[c.ID]
	if !ok || !m.report() || c.ReportArchivedBy <= 0 {
		return 0
	}
	start := c
	for c.ReportArchivedBy > 0 {
		next := rows[c.ReportArchivedBy]
		if next == nil || next.Body == "" || next.ID <= c.ID || next.CardID != start.CardID || next.BoardID != start.BoardID {
			return 0
		}
		m, ok := meta[next.ID]
		if !ok || !m.report() {
			return 0
		}
		c = next
	}
	if c.ReportArchivedBy != 0 {
		return 0
	}
	return c.ID
}

var (
	dispatchAttachment      = regexp.MustCompile(`/api/v1/attachments/[0-9a-f]{32}`)
	dispatchHumanCommentRef = regexp.MustCompile(`(?i)(?:评论[ \t]*ID|comment[ \t]+ID)[ \t]*([0-9]+)`)
	dispatchAnyApprovalLine = regexp.MustCompile(`(?m)^Slate review: (?:[0-9a-f]{6}|[0-9a-f]{40}|[0-9a-f]{64})\.\.(?:[0-9a-f]{6}|[0-9a-f]{40}|[0-9a-f]{64})\r?$`)
)

// A pending numbered blocker may have multline explanation, proof, code or
// reproduction following its checklist line. Retain the complete original,
// rather than guessing where the explanation ends. Legacy metadata cannot
// establish all IDs safely and is therefore conservatively protected.
func dispatchHasPending(m dispatchReportMeta, pending map[string]bool) bool {
	if len(pending) == 0 {
		return false
	}
	if m.ReworkState != "blocked" && m.ReworkState != "accepted" {
		return false
	}
	if m.ReworkItems == nil {
		return true
	}
	for id := range m.ReworkItems {
		if pending[id] {
			return true
		}
	}
	return false
}

func dispatchHistoricalBody(c *kanban.Comment, m dispatchReportMeta, target int64, archived bool) (string, bool) {
	if target <= 0 {
		return "", false
	}
	reason := "Earlier development handoff superseded by a later confirmed handoff"
	if archived {
		reason = "Historical report folded into a later report"
	}
	parts := []string{fmt.Sprintf("[%s, comment ID %d. Full original comment ID %d remains in card history; this index is not fresh evidence or approval.]", reason, target, c.ID)}
	if len(m.TestRuns) > 0 {
		parts = append(parts, "Historical recorded test checkpoints (not fresh validation):")
		for _, line := range m.TestRuns {
			if len(strings.Fields(line)) != 11 || len(line) > 400 {
				return "", false
			}
			parts = append(parts, "Slate test: "+line)
		}
	}
	if m.Shots != nil {
		parts = append(parts, fmt.Sprintf("Historical screenshot metadata: iteration=%d development_comment=%d approved=%t deferred=%t.", m.Shots.Iteration, m.Shots.Development, m.Shots.Approved, m.Shots.Deferred))
	}
	paths := dispatchAttachment.FindAllString(c.Body, -1)
	slices.Sort(paths)
	paths = slices.Compact(paths)
	if len(paths) > 0 {
		parts = append(parts, "Original attachment references:", strings.Join(paths, "\n"))
	}
	body := strings.Join(parts, "\n")
	return body, len(body) < len(c.Body)
}

func dispatchPromptComments(ordered []*kanban.Comment, pendingIDs []string) []*kanban.Comment {
	pending := map[string]bool{}
	for _, id := range pendingIDs {
		pending[id] = true
	}
	rows := make(map[int64]*kanban.Comment, len(ordered))
	meta := map[int64]dispatchReportMeta{}
	protected := map[int64]bool{}
	var latestDevelopment int64
	for _, c := range ordered {
		rows[c.ID] = c
		if c.AuthorKind == string(kanban.ActorHuman) {
			for _, match := range dispatchHumanCommentRef.FindAllStringSubmatch(c.Body, -1) {
				if id, err := strconv.ParseInt(match[1], 10, 64); err == nil {
					protected[id] = true
				}
			}
		}
		// Decisions and approvals are protected, regardless of whether they
		// are themselves eligible reports. Preserve referenced evidence IDs.
		var evidence struct {
			Decision *kanban.DecisionAction `json:"decision"`
			Shots    *struct {
				Approved    bool  `json:"approved"`
				Development int64 `json:"development"`
			} `json:"runtime_shots"`
		}
		if c.Ext != "" && json.Unmarshal([]byte(c.Ext), &evidence) == nil {
			if evidence.Decision != nil && evidence.Decision.Action != "" {
				protected[c.ID] = true
				protected[evidence.Decision.Ref] = true
			}
			if evidence.Shots != nil && evidence.Shots.Approved {
				protected[c.ID] = true
				protected[evidence.Shots.Development] = true
			}
		}
		if m, ok := dispatchReportMetadata(c); ok {
			meta[c.ID] = m
			if m.development() {
				latestDevelopment = max(latestDevelopment, c.ID)
			}
			if m.Proof != "" || m.Marker == reviewApproved || dispatchAnyApprovalLine.MatchString(c.Body) || dispatchHasPending(m, pending) {
				protected[c.ID] = true
			}
		}
	}
	out := make([]*kanban.Comment, 0, len(ordered))
	for _, c := range ordered {
		m, known := meta[c.ID]
		if !known || protected[c.ID] || c.ID == latestDevelopment {
			out = append(out, c)
			continue
		}
		target := dispatchArchiveTarget(c, rows, meta)
		archived := target != 0
		if !archived && c.ReportArchivedBy == 0 && m.development() && latestDevelopment > c.ID {
			target = latestDevelopment
		}
		if body, ok := dispatchHistoricalBody(c, m, target, archived); ok {
			clone := *c
			clone.Body = body
			out = append(out, &clone)
		} else {
			out = append(out, c)
		}
	}
	return kanban.CompactCommentContext(ordered, out)
}
