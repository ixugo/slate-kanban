package desktop

import (
	"errors"
	"fmt"
	"strings"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

// dispatchReplyFormatError is intentionally limited to the model's receipt
// shape and rework syntax. Invalid permissions, persistence, Git, and actual
// failed checks never become automatic format corrections.
type dispatchReplyFormatError struct {
	cause       error
	problem     string
	corrections int
}

func (e *dispatchReplyFormatError) Error() string { return e.GetMessage() }
func (e *dispatchReplyFormatError) Unwrap() error { return e.cause }
func (e *dispatchReplyFormatError) GetMessage() string {
	return fmt.Sprintf("%s (format corrections: %d/%d). Keep existing work; correct the indicated receipt fields or supply actual missing evidence before resuming", e.problem, e.corrections, dispatchFormatCorrections)
}

func correctionProblem(err error) string {
	var readable interface{ GetMessage() string }
	if errors.As(err, &readable) {
		return readable.GetMessage()
	}
	return err.Error()
}

func newFormatError(err error) *dispatchReplyFormatError {
	return &dispatchReplyFormatError{cause: err, problem: correctionProblem(err)}
}

func isLocalMCPFault(err error) bool {
	return errors.Is(err, errHostMCPTimeout) || errors.Is(err, mcpapi.ErrResultValidationTimeout) || errors.Is(err, mcpapi.ErrResultValidationInterrupted)
}

func developmentFormatError(err error) *dispatchReplyFormatError {
	if err == nil || isLocalMCPFault(err) {
		return nil
	}
	var format *dispatchReplyFormatError
	if errors.As(err, &format) {
		return format
	}
	if errors.Is(err, errReceiptJSON) || errors.Is(err, errReceiptFields) || errors.Is(err, errReceiptSize) || errors.Is(err, errReceiptScope) {
		return newFormatError(err)
	}
	return nil
}

func validateReviewReceipt(reply dispatchReply, comments []*kanban.Comment) error {
	if err := kanban.ValidateTestReceiptLines(reply.Summary, comments...); err != nil {
		return newFormatError(err)
	}
	if reply.DeliveryScope != nil || len(reply.Replies) > 0 {
		return structuredFormat("review must not include development replies or delivery_scope")
	}
	switch reply.Outcome {
	case "passed", "failed", "waiting", "blocked", outcomeContinue:
	default:
		return structuredFormat("invalid review outcome")
	}
	if reply.Outcome == "passed" && strings.TrimSpace(reply.Items) != "" {
		if _, err := parseLegacyRegression(reply.Items); err != nil {
			return newFormatError(err)
		}
	}
	if reply.Outcome == outcomeContinue {
		return validateContinuationReceipt(reply)
	}
	if reply.Outcome == "failed" {
		if err := kanban.ValidateFailedReviewReceipt(reply.Summary, returnKind(reply.Summary) == "correction"); err != nil {
			return newFormatError(err)
		}
	}
	return nil
}

func validateDevelopmentReceipt(reply dispatchReply, comments []*kanban.Comment) error {
	if err := kanban.ValidateTestReceiptLines(reply.Summary, comments...); err != nil {
		return newFormatError(err)
	}
	switch reply.Outcome {
	case "blocked":
		return nil
	case outcomeContinue:
		return validateContinuationReceipt(reply)
	case outcomeReady, outcomeReported:
	default:
		return newFormatError(fmt.Errorf("%w: outcome must be ready, reported, blocked or continue", errReceiptFields))
	}
	if !validTaskItems(reply.Items) {
		return newFormatError(fmt.Errorf("%w: items must be standalone Markdown checklist lines", errReceiptFields))
	}
	if !deliveredTaskItems(reply.Items) {
		// A checked/unchecked list is structurally valid. Unfinished work is
		// a real delivery issue, not something syntax can repair.
		return nil
	}
	summary, _, err := resolveHostScope(reply)
	if err != nil {
		if errors.Is(err, kanban.ErrInvalidInput) {
			return newFormatError(err)
		}
		return err
	}
	if reply.structured == nil {
		if err := kanban.ValidateDecisionReceipt(comments, summary, nil); err != nil {
			return newFormatError(err)
		}
	}
	if err := kanban.ValidateDevelopmentReworkReplies(comments, summary, reply.Replies); err != nil {
		if errors.Is(err, kanban.ErrInvalidInput) {
			return newFormatError(err)
		}
		return err
	}
	return nil
}

func formatCorrectionPrompt(failure *dispatchReplyFormatError, attempt int, requireScope bool) string {
	prompt := fmt.Sprintf(`FORMAT CORRECTION %d/%d — previous handoff rejected: %s.
Correct only the final receipt formatting in this same task session. Existing implementation and worktree are preserved. Do not edit files, rerun the completed test suite, change the card or invent evidence. Reuse only verified evidence already obtained for this task. If real implementation or evidence is absent but the next step is independently actionable, return outcome "continue", state the concrete next step, and leave items empty, replies and delivery_scope null. If truly external, return "blocked".
Return one JSON object with top-level "outcome", "summary", "items" (strings), "replies" (array of {"id":"R1-01","text":"修复与新证据"} or null), and "delivery_scope" (object or null), with no prose or fence. Outcome is ready, reported, blocked or continue. A ready/reported summary retains the five delivery markers and actual evidence for the reader, but MUST NOT contain numbered rework checkboxes or a Slate scope row when using typed fields. "replies" contains exactly one object per currently pending rework ID, with the actual fix, assertion and observed result, not a reference alone, placeholder, punctuation, duplicate or copied prior evidence. Use null if no pending blockers. "items" contains only checked Markdown lines for completed implementation items. Preserve previously verified screenshot references and actual test evidence; do not repeat work.`, attempt, dispatchFormatCorrections, failure.problem)
	if requireScope {
		prompt += "\n" + scopeInstructions
	}
	return prompt
}
