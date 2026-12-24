package desktop

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"slate-kanban/internal/core/kanban"
)

// A context read is not a renewed receipt fence. A legitimate comment may
// arrive without changing card.Version: this old native invocation can see
// that delta, but all its state-changing MCP tools still use expected.
func (d *dispatchRun) recoverScopedTaskContext(ctx, hostCtx context.Context, job dispatchJob, expected *kanban.CardDetail, original string) (string, bool, error) {
	if expected == nil || hostCtx.Err() != nil || ctx.Err() != nil {
		return "", false, errDispatchSuperseded
	}
	current, err := d.checkJob(ctx, job)
	if err != nil {
		return "", false, err
	}
	if hostCtx.Err() != nil || ctx.Err() != nil || current.ID != expected.ID || current.BoardID != expected.BoardID || current.ColumnID != expected.ColumnID {
		return "", false, errDispatchSuperseded
	}
	if current.Version != expected.Version {
		// Card.Version changes on releases/reclaims as well as mutations.
		// No separate immutable claim generation is stored on older cards.
		// Only identify the version conflict; never expose newer card data
		// through an endpoint which might belong to an old same-name lease.
		return fmt.Sprintf("Slate task context is stale. Original claim version %d; currently observed card version %d. This invocation has no authority to read the new version's task data or submit evidence, approvals or results. Preserve existing work; stop additional work and allow this native invocation to finish without another submission. The dispatcher must use a fresh scoped claim before continuing.", expected.Version, current.Version), true, nil
	}
	if current.ColumnInstruction == expected.ColumnInstruction && sameDispatchFeedback(expected.Comments, current.Comments, job.actor().Name) {
		return original, false, nil
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Slate task context is stale. Current card version %d; original feedback digest %s; current feedback digest %s. This read-only observation does NOT renew the claim, acceptance tools or submit_result fence. Do not submit an old or new receipt with these expired tools. Preserve existing work; stop further implementation or review and allow this native invocation to finish normally. Slate will requeue/recheck under its verified context.\n", current.Version, kanban.DispatchFeedbackDigest(expected.Comments, job.actor().Name), kanban.DispatchFeedbackDigest(current.Comments, job.actor().Name))
	if current.ColumnInstruction != expected.ColumnInstruction {
		out.WriteString("The column instruction changed; restore the complete authority in the next scoped invocation.\n")
	}
	external := func(c *kanban.Comment) bool {
		return c.AuthorKind == string(kanban.ActorHuman) || c.AuthorKind == string(kanban.ActorAgent) && c.Author != "" && c.Author != job.actor().Name && strings.TrimSpace(c.Body) != ""
	}
	old := map[int64]*kanban.Comment{}
	for _, c := range expected.Comments {
		if external(c) {
			old[c.ID] = c
		}
	}
	var omitted int
	for _, c := range current.Comments {
		if !external(c) {
			continue
		}
		prev := old[c.ID]
		delete(old, c.ID)
		if prev != nil && prev.Body == c.Body && prev.Author == c.Author && prev.AuthorKind == c.AuthorKind {
			continue
		}
		body := kanban.ProjectRegisteredTestComment(c).Body
		line := fmt.Sprintf("Changed/new comment %d (%s, %s), data: %q\n", c.ID, c.AuthorKind, c.Author, body)
		if out.Len()+len(line) > maxReviewFeedbackBytes {
			omitted++
			continue
		}
		out.WriteString(line)
	}
	removed := make([]int64, 0, len(old))
	for id := range old {
		removed = append(removed, id)
	}
	slices.Sort(removed)
	for _, id := range removed {
		line := fmt.Sprintf("Removed or superseded comment ID: %d\n", id)
		if out.Len()+len(line) > maxReviewFeedbackBytes {
			omitted++
			continue
		}
		out.WriteString(line)
	}
	if omitted > 0 {
		fmt.Fprintf(&out, "%d changed entries omitted by bounded read-only delta; the next fresh scoped invocation must recover them.\n", omitted)
	}
	return out.String(), true, nil
}
