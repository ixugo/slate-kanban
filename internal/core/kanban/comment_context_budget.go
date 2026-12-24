package kanban

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// ContextHistoryBudgetBytes applies to the current outgoing comment payload,
// not cumulative provider token usage. Protected material may exceed it.
const ContextHistoryBudgetBytes = 48 * 1024

// Plain reports have no structured obligations. Only byte-identical reports
// from the same AI author/card can be safely treated as duplicate prose.
func plainDuplicateCandidate(c *Comment) bool {
	return c.AuthorKind == string(ActorAgent) && (c.Ext == "" || c.Ext == "{}") &&
		longReport(c.Body) && len(attachmentTokens(c.Body)) == 0 &&
		!strings.Contains(c.Body, "Slate ") && !strings.Contains(c.Body, "<!--") &&
		!strings.Contains(c.Body, "slate-upload:") &&
		!strings.Contains(c.Body, "- [ ]") && !strings.Contains(c.Body, "- [x]") &&
		!strings.Contains(c.Body, "- [X]")
}

func samePlainReport(a, b *Comment) bool {
	return plainDuplicateCandidate(a) && plainDuplicateCandidate(b) &&
		a.CardID == b.CardID && a.BoardID == b.BoardID && a.Author == b.Author && a.Body == b.Body
}

// Explicit references protect source bodies even if their content repeats.
func duplicateProtected(rows []*Comment) map[int64]bool {
	protected := map[int64]bool{}
	_, history, err := recoverAcceptance(rows)
	if err != nil {
		for _, row := range rows {
			protected[row.ID] = true
		}
		return protected
	}
	for _, ev := range history {
		protected[ev.SourceCommentID] = true
	}
	for _, row := range rows {
		if d := decisionOf(row); d.Action != "" {
			protected[d.Ref] = true
		}
		if row.AuthorKind != string(ActorHuman) {
			continue
		}
		for _, match := range historyHumanRef.FindAllStringSubmatch(row.Body, -1) {
			if id, err := strconv.ParseInt(match[1], 10, 64); err == nil {
				protected[id] = true
			}
		}
	}
	return protected
}

// foldExactDuplicateComments marks old duplicates in the same transaction as
// the newest comment. The source body and attachment/audit references survive.
func (u *unit) foldExactDuplicateComments(ctx context.Context, target *Comment) error {
	if !plainDuplicateCandidate(target) {
		return nil
	}
	rows, err := u.comment.ListByCard(ctx, target.CardID)
	if err != nil {
		return err
	}
	protected := duplicateProtected(rows)
	var ids []int64
	for _, row := range rows {
		if row.ID < target.ID && row.ReportArchivedBy == 0 && !protected[row.ID] && samePlainReport(row, target) {
			ids = append(ids, row.ID)
		}
	}
	return u.foldReports(ctx, target, ids)
}

// CompactCommentContext is a projection applied to both dispatch entry points.
// It also removes duplicate prose from pre-existing comments without mutating
// their storage. At the history budget only already-safe historical indexes
// may shrink further. Human comments, pending blockers, and actionable or
// unknown evidence are never trimmed merely to reach a byte target.
func CompactCommentContext(original, projected []*Comment) []*Comment {
	protected := duplicateProtected(original)
	type key struct {
		board, card int64
		actor, body string
	}
	latest := map[key]int64{}
	byID := make(map[int64]*Comment, len(original))
	for _, row := range original {
		byID[row.ID] = row
		if plainDuplicateCandidate(row) {
			k := key{row.BoardID, row.CardID, row.Author, row.Body}
			latest[k] = max(latest[k], row.ID)
		}
	}
	result := make([]*Comment, 0, len(projected))
	size := 0
	for _, row := range projected {
		orig := byID[row.ID]
		if orig != nil && protected[row.ID] {
			row = orig
		}
		if orig != nil && !protected[row.ID] && plainDuplicateCandidate(orig) {
			k := key{orig.BoardID, orig.CardID, orig.Author, orig.Body}
			if id := latest[k]; id > row.ID {
				copy := *row
				copy.Body = fmt.Sprintf("[Duplicate AI report; comment ID %d repeats comment ID %d. Original remains available; not new evidence.]", row.ID, id)
				row = &copy
			}
		}
		result = append(result, row)
		size += len(row.Body) + len(row.Ext)
	}
	if size <= ContextHistoryBudgetBytes {
		return projectRegisteredTestComments(result)
	}
	for i, row := range result {
		orig := byID[row.ID]
		if orig == nil || protected[row.ID] || row.Body == orig.Body ||
			strings.Contains(row.Body, "Slate test:") || strings.Contains(row.Body, RegisteredTestReference) || strings.Contains(row.Body, "Historical screenshot") || strings.Contains(row.Body, "Duplicate AI report") ||
			len(attachmentTokens(row.Body)) > 0 {
			continue
		}
		copy := *row
		copy.Body = fmt.Sprintf("[Historical comment ID %d; source available in card history, not new evidence.]", row.ID)
		result[i] = &copy
	}
	return projectRegisteredTestComments(result)
}
