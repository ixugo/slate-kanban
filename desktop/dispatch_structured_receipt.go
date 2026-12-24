package desktop

import (
	"context"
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
func (d *dispatchRun) validateFormalReceipt(ctx context.Context, actor kanban.Actor, reply dispatchReply, expected *kanban.CardDetail, review bool) error {
	if err := validateStructuredAgainstCard(reply, expected, review); err != nil {
		return err
	}
	shared := mcpapi.ReceiptReply{Outcome: reply.Outcome, DeliveryScope: reply.DeliveryScope, Structured: (*mcpapi.StructuredReceipt)(reply.structured)}
	if err := mcpapi.ValidateStructuredScopeLinks(ctx, d.core, shared, expected, review); err != nil {
		return adaptStructuredError(err)
	}
	return adaptStructuredError(mcpapi.ValidateStructuredRootCauseProof(ctx, d.core, actor, shared, expected, review))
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
	role := "Completed development may include result.commit_message (one conventional Git subject for this round, under 72 characters; Slate commits, absent/invalid falls back). Completed development needs checked task_items, actual replies to all pending rework/decisions, and delivery_scope. Full has no deferred checks; limited/integration identify unverified checks and owners. Only allowed independent runtime UI evidence may be deferred. delivery_scope follow_up_of/regression_of/verifies take actual same-board task IDs, never current card or comment IDs; use [] if no genuine relation, null preserves existing links."
	if review {
		role = "Failed needs distinct actual blockers with IDs, reproduction, expected/actual, fix and retest. Optional root_cause_evidence/root_cause_test_id only for actual new diagnosis with a current completed server-timed UUID from start_acceptance_batch/finish_acceptance_batch or start_test_run/finish_test_run; tests[].id is not the UUID. Omit both if no such test and preserve failed verdict. Passed needs actual independent test observations in evidence and regression_paths of actually executed tests (Slate determines changed/reused from Git; use regression_exemption only for non-behavioral changes). Optional empty sections may be omitted. Waiting/blocked explain the external blocker in summary/evidence, never blockers. Continue is for remaining independently actionable checks."
	}
	return "Submit the final result using scoped submit_result (stages only; no card movement), MCP acceptance is mandatory; native text or JSON is not a handoff. Follow exactly one nested result branch. Host supplies version, absent empty sections and inapplicable fields. Correct all listed field errors in this session without repeating work. Human text has no machine labels, checkboxes or local image links. Use actual staged screenshot filenames/captions, actual test checkpoints (id/environment/command/scope/evidence are sanitized single-token labels such as dev-113-1, macos-arm64, pnpm-test, preview-regression, exit-zero; start alphanumeric, then letters, digits, . _ -, max 48; never copy a shell command or prose into tests fields; put real details in top-level evidence; full Git SHA; Unix seconds; exit string; distinct run ID for each actual execution). Never invent evidence or change an actual failure to passing. " + role + "\nJSON schema: " + string(structuredReceiptSchema(review))
}

func resultAlreadySubmitted(s dispatchSession) bool {
	if s.resultTool == nil {
		return false
	}
	_, ok := s.resultTool.Accepted()
	return ok
}
