package kanban

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type reportMeta struct {
	Kind        string            `json:"report_kind"`
	Marker      string            `json:"desktop_marker"`
	Round       int               `json:"failed_review_round"`
	ReworkState string            `json:"rework_state"`
	ReworkItems map[string]string `json:"rework_items"`
	Decision    *DecisionAction   `json:"decision"`
	Proof       string            `json:"proof"`
	Tests       []string          `json:"test_runs"`
	Shots       *shotProof        `json:"runtime_shots"`
}

func reportMetadata(c *Comment) (reportMeta, bool) {
	var m reportMeta
	if c.AuthorKind != string(ActorAgent) || c.Ext == "" || c.Body == "" {
		return m, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(c.Ext), &m) != nil || json.Unmarshal([]byte(c.Ext), &fields) != nil {
		return m, false
	}
	for k := range fields {
		switch k {
		case "report_kind", "desktop_marker", "failed_review_round", "rework_state", "rework_items", "decision", "proof", "test_runs", "runtime_shots", "description_sha256", "dispatch_feedback":
		default:
			return m, false
		}
	}
	return m, true
}
func (m reportMeta) development() bool {
	return m.Kind == "development_handoff" || m.Marker == "<!-- slate-desktop:development-confirmed -->"
}
func (m reportMeta) standaloneTests() bool {
	return (m.Kind == "" || m.Kind == "test_report") && m.Marker == "" && m.Round == 0 && m.Decision == nil && m.Proof == "" && m.Shots == nil && m.ReworkState == "" && len(m.Tests) > 0
}
func (m reportMeta) report() bool { return m.development() || m.Round > 0 || m.standaloneTests() }
func reportIndex(rows []*Comment) map[int64]*Comment {
	idx := make(map[int64]*Comment, len(rows))
	for _, row := range rows {
		idx[row.ID] = row
	}
	return idx
}
func archiveTarget(row *Comment, index map[int64]*Comment) int64 {
	if row.ReportArchivedBy <= 0 {
		return 0
	}
	m, ok := reportMetadata(row)
	if !ok || !m.report() {
		return 0
	}
	start := row
	for row.ReportArchivedBy > 0 {
		next := index[row.ReportArchivedBy]
		if next == nil || next.ID <= row.ID || next.CardID != start.CardID || next.BoardID != start.BoardID {
			return 0
		}
		m, ok := reportMetadata(next)
		if !ok || !m.report() {
			return 0
		}
		row = next
	}
	return row.ID
}
func archivedReportTarget(row *Comment, index map[int64]*Comment) bool {
	return archiveTarget(row, index) > 0
}

func markReportKind(ext, kind string) (string, error) {
	fields := map[string]json.RawMessage{}
	if ext != "" {
		if err := json.Unmarshal([]byte(ext), &fields); err != nil {
			return "", err
		}
	}
	raw, _ := json.Marshal(kind)
	fields["report_kind"] = raw
	data, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return string(data), checkCommentExt(string(data))
}
func (u *unit) foldReports(ctx context.Context, target *Comment, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	if err := u.comment.FoldReports(ctx, target.CardID, ids, target.ID); err != nil {
		return wrapDB("归档历史报告", err)
	}
	return nil
}
func longReport(body string) bool {
	return utf8.RuneCountInString(body) >= 500 || strings.Count(body, "\n") >= 8
}

func testConditions(lines []string) (map[[4]string]TestRun, bool) {
	keys := map[[4]string]TestRun{}
	for _, line := range lines {
		r, err := parseTestRun(line)
		if err != nil {
			return nil, false
		}
		if r.State != "passed" && r.State != "failed" {
			return nil, false
		}
		keys[r.sameTest()] = r
	}
	return keys, len(keys) > 0
}

// Standalone reports may be superseded only by a later report from the same
// responsible agent with fully matched test revision, environment, command,
// and scope. Independent running tests remain visible.
func testsSuperseded(old, latest reportMeta) bool {
	before, ok := testConditions(old.Tests)
	if !ok {
		return false
	}
	after, ok := testConditions(latest.Tests)
	if !ok {
		return false
	}
	for k := range before {
		if _, exists := after[k]; !exists {
			return false
		}
	}
	return true
}
func (u *unit) foldSupersededReports(ctx context.Context, target *Comment) error {
	m, ok := reportMetadata(target)
	if plainDuplicateCandidate(target) {
		return u.foldExactDuplicateComments(ctx, target)
	}
	if !ok || (!m.development() && !m.standaloneTests()) {
		return nil
	}
	rows, err := u.comment.ListByCard(ctx, target.CardID)
	if err != nil {
		return err
	}
	var ids []int64
	for _, row := range rows {
		if row.ID >= target.ID || row.ReportArchivedBy != 0 || row.Author != target.Author || !longReport(row.Body) {
			continue
		}
		old, ok := reportMetadata(row)
		if !ok {
			continue
		}
		if m.development() && old.development() || m.standaloneTests() && old.standaloneTests() && testsSuperseded(old, m) {
			ids = append(ids, row.ID)
		}
	}
	return u.foldReports(ctx, target, ids)
}

var historyHumanRef = regexp.MustCompile(`(?i)(?:评论[ \t]*ID|comment[ \t]+ID)[ \t]*([0-9]+)`)

// ArchivedReportContext replaces only demonstrably archived, superseded
// records with an evidence index. All concrete acceptance gates continue to
// read the full originals. Unknown metadata fails open.
func ArchivedReportContext(rows []*Comment) []*Comment {
	pending, err := PendingReworkIDs(rows)
	if err != nil {
		return projectRegisteredTestComments(rows)
	}
	idx := reportIndex(rows)
	protected := map[int64]bool{}
	for _, row := range rows {
		if row.AuthorKind == string(ActorHuman) {
			for _, match := range historyHumanRef.FindAllStringSubmatch(row.Body, -1) {
				if id, err := strconv.ParseInt(match[1], 10, 64); err == nil {
					protected[id] = true
				}
			}
		}
		d := decisionOf(row)
		if d.Action != "" {
			protected[row.ID] = true
			protected[d.Ref] = true
		}
		var evidence struct {
			Shots *shotProof `json:"runtime_shots"`
			Proof string     `json:"proof"`
		}
		if json.Unmarshal([]byte(row.Ext), &evidence) == nil {
			if evidence.Shots != nil && evidence.Shots.Approved {
				protected[row.ID] = true
				protected[evidence.Shots.Development] = true
			}
			if evidence.Proof != "" {
				protected[row.ID] = true
			}
		}
		if reviewLine.MatchString(reworkText(row.Body)) {
			protected[row.ID] = true
		}
	}
	result := make([]*Comment, 0, len(rows))
	for _, row := range rows {
		target := archiveTarget(row, idx)
		m, ok := reportMetadata(row)
		if !ok || target <= 0 || protected[row.ID] {
			result = append(result, row)
			continue
		}
		retain := false
		if m.ReworkState == "blocked" && len(pending) > 0 {
			if m.ReworkItems == nil {
				retain = true
			}
			for id := range m.ReworkItems {
				if slices.Contains(pending, id) {
					retain = true
				}
			}
			// Malformed metadata cannot make a visible pending blocker disappear.
			for _, match := range suspectBlocker.FindAllStringSubmatch(reworkText(row.Body), -1) {
				if slices.Contains(pending, match[1]) {
					retain = true
				}
			}
		}
		if retain {
			result = append(result, row)
			continue
		}
		parts := []string{fmt.Sprintf("[Historical report folded into a later report, comment ID %d. Full original comment ID %d remains available in card history; this is an index, not a new finding or approval.]", target, row.ID)}
		if len(m.Tests) > 0 {
			if RegisteredTestCount(row) != len(m.Tests) {
				retain = true
			} else {
				parts = append(parts, RegisteredTestReference)
			}
		}
		if retain {
			result = append(result, row)
			continue
		}
		if m.Shots != nil {
			parts = append(parts, fmt.Sprintf("Historical screenshot metadata: iteration=%d development_comment=%d approved=%t deferred=%t.", m.Shots.Iteration, m.Shots.Development, m.Shots.Approved, m.Shots.Deferred))
		}
		for _, token := range attachmentTokens(row.Body) {
			parts = append(parts, "/api/v1/attachments/"+token)
		}
		body := strings.Join(parts, "\n")
		if len(body) >= len(row.Body) {
			result = append(result, row)
			continue
		}
		copy := *row
		copy.Body = body
		copy.Ext = ""
		result = append(result, &copy)
	}
	return CompactCommentContext(rows, result)
}
