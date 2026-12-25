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
func (d *dispatchRun) validateFormalReceipt(ctx context.Context, actor kanban.Actor, reply dispatchReply, expected *kanban.CardDetail, review bool, head ...string) error {
	if err := validateStructuredAgainstCard(reply, expected, review); err != nil {
		return err
	}
	if review && (reply.Outcome == "waiting" || reply.Outcome == "blocked") && len(head) > 0 {
		if err := d.core.ValidateReviewWait(ctx, actor, expected, head[0], reply.structured.ReviewWait); err != nil {
			if errors.Is(err, kanban.ErrInvalidInput) {
				return structuredFormat(err.Error())
			}
			return err
		}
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
	role := "Ready/reported: task_items contains only actually completed development checks (all done=true); unfinished development uses continue/blocked, never false completion. Independently deferred evidence belongs in delivery_scope.unverified, and required runtime screenshots may defer only with runtime_screenshot_deferral under the existing gate. replies/decision_replies are only for current unresolved IDs, not ordinary task items. Optional commit_message is one conventional subject under 72 characters; Slate commits. Any genuine scope links must be same-board task IDs, not comment IDs. Full means no deferred checks. Only sanctioned independent runtime UI evidence may defer via limited scope."
	if review {
		role = "Passed: actual independent assertions/outcomes in evidence and result.regression_paths of literal test paths actually executed. Slate identifies changed vs reused; do not classify files yourself. Only non-behavioral changes may use result.regression_exemption. Failed: distinct real blockers with reproduction, expected/actual, fix and retest; preserve failed verdict. Optional root cause proof only with the actual completed server run UUID; omit both proof fields otherwise. Waiting/blocked: result.review_wait must name actual external blockers with precise affected criterion and observed evidence, completed local subscope evidence (reuse available real run IDs), and an empty remaining_local_checks array. Use scoped prerequisite tools for same-board dependencies. If any local check remains, use continue and perform it. This report does not pass an unverified criterion."
	}
	return "Submit only via scoped submit_result using its advertised inputSchema and exactly one result branch. Native JSON/prose is not handoff. Empty optional sections may be omitted. Registered test runs already have server evidence; omit tests rather than copying timings/IDs. Legacy tests are only for an actual unregistered checkpoint when needed. Use staged screenshot filenames/captions, not local paths or old images. Keep human fields concise; no machine markers, duplicated logs, timing lists or handoff parameters. Correct field errors in the same session without repeating work or inventing evidence. " + role
}

func resultAlreadySubmitted(s dispatchSession) bool {
	if s.resultTool == nil {
		return false
	}
	_, ok := s.resultTool.Accepted()
	return ok
}
