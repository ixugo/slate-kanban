package desktop

import (
	"encoding/json"
	"errors"
	"fmt"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

type taskCheck = mcpapi.ReceiptTaskCheck
type regressionReceipt = mcpapi.RegressionReceipt
type screenshotReceipt = mcpapi.ScreenshotReceipt
type structuredDispatchReceipt mcpapi.StructuredReceipt

func (r structuredDispatchReceipt) render(review bool) (dispatchReply, error) {
	reply, err := mcpapi.StructuredReceipt(r).Render(review)
	return adaptStructuredReply(reply), adaptStructuredError(err)
}
func adaptStructuredReply(reply mcpapi.ReceiptReply) dispatchReply {
	return dispatchReply{Outcome: reply.Outcome, Summary: reply.Summary, Items: reply.Items, Replies: reply.Replies, DeliveryScope: reply.DeliveryScope, structured: (*structuredDispatchReceipt)(reply.Structured)}
}
func adaptStructuredError(err error) error {
	var format *mcpapi.ReceiptFormatError
	if errors.As(err, &format) {
		return newFormatError(err)
	}
	return err
}
func parseStructuredReceipt(raw []byte, review bool) (dispatchReply, error) {
	reply, err := mcpapi.ParseStructuredReceipt(raw, review)
	return adaptStructuredReply(reply), adaptStructuredError(err)
}
func validateStructuredAgainstCard(reply dispatchReply, expected *kanban.CardDetail, review bool) error {
	return adaptStructuredError(mcpapi.ValidateStructuredAgainstCard(mcpapi.ReceiptReply{Outcome: reply.Outcome, Summary: reply.Summary, Items: reply.Items, Replies: reply.Replies, DeliveryScope: reply.DeliveryScope, Structured: (*mcpapi.StructuredReceipt)(reply.structured)}, expected, review))
}
func structuredReceiptSchema(review bool) json.RawMessage {
	return mcpapi.StructuredReceiptSchema(review)
}
func legacyStructuredReceiptSchema(review bool) json.RawMessage {
	return mcpapi.LegacyStructuredReceiptSchema(review)
}
func structuredFormat(problem string) error {
	return newFormatError(fmt.Errorf("%w: %s", errReceiptFields, problem))
}

func structuredReceiptPrompt(review bool) string {
	role := "Completed development needs checked task_items, actual replies to all pending rework/decisions, and delivery_scope. Full has no deferred checks; limited/integration identify unverified checks and owners. Only allowed independent runtime UI evidence may be deferred."
	if review {
		role = "Failed needs distinct actual blockers with IDs, reproduction, expected/actual, fix and retest. Passed needs independent evidence and regression declarations for changed code. Waiting/blocked explain the external blocker in summary/evidence, never blockers. Continue is for remaining independently actionable checks."
	}
	return "Submit the final result using scoped submit_result (stages only; no card movement), or return the same role-specific JSON object if unavailable. Follow exactly one nested result branch. Host supplies version and inapplicable fields. Correct specific field errors in this session without repeating work. Human text has no machine labels, checkboxes or local image links. Use actual staged screenshot filenames/captions, actual test checkpoints (full Git SHA; single-token labels (start alphanumeric, then letters, digits, . _ -, max 48); Unix seconds; exit string; use a distinct run ID for each real execution, including role when needed). Never invent evidence or change an actual failure to passing. " + role + "\nJSON schema: " + string(structuredReceiptSchema(review))
}

func resultAlreadySubmitted(s dispatchSession) bool {
	if s.resultTool == nil {
		return false
	}
	_, ok := s.resultTool.Accepted()
	return ok
}
