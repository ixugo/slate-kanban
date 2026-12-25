package desktop

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slate-kanban/internal/core/kanban"
	"strings"
)

// Peer turns are deliberately disjoint from review verdicts and development handoffs.
func dualReceiptSchema(review bool) json.RawMessage {
	var schema map[string]any
	if err := json.Unmarshal(structuredReceiptSchema(review), &schema); err != nil {
		panic(err)
	}
	result := schema["properties"].(map[string]any)["result"].(map[string]any)
	outcomes := result["anyOf"].([]any)
	outcome := "answer_peer"
	if review {
		outcome = "ask_peer"
	}
	result["anyOf"] = append(outcomes, map[string]any{"type": "object", "additionalProperties": false, "required": []string{"outcome"}, "properties": map[string]any{"outcome": map[string]any{"type": "string", "enum": []string{outcome}}}})
	raw, err := json.Marshal(schema)
	if err != nil {
		panic(err)
	}
	return raw
}
func parseDispatchReceipt(raw []byte, review, dual bool) (dispatchReply, error) {
	if dual {
		var envelope struct {
			Summary string `json:"summary"`
			Result  struct {
				Outcome string `json:"outcome"`
			} `json:"result"`
		}
		if err := jsonv2.Unmarshal(raw, &envelope, jsonv2.RejectUnknownMembers(true)); err == nil && (envelope.Result.Outcome == "ask_peer" || envelope.Result.Outcome == "answer_peer") {
			if review != (envelope.Result.Outcome == "ask_peer") || len(strings.TrimSpace(envelope.Summary)) == 0 || len(envelope.Summary) > 2000 {
				return dispatchReply{}, structuredFormat("invalid peer dialogue role or length")
			}
			return dispatchReply{Outcome: envelope.Result.Outcome, Summary: strings.TrimSpace(envelope.Summary)}, nil
		}
	}
	return parseStructuredReceipt(raw, review)
}
func isPeerReply(r dispatchReply) bool { return r.Outcome == "ask_peer" || r.Outcome == "answer_peer" }
func validatePeerReply(ctx context.Context, reply dispatchReply, expected *kanban.CardDetail, review bool, dir, head string, feedbackIDs []int64) error {
	if !isPeerReply(reply) || expected == nil || strings.Contains(reply.Summary, "Slate test:") || strings.Contains(reply.Summary, "<!-- slate-") || strings.Contains(reply.Summary, "slate-upload:") {
		return structuredFormat("no current peer task")
	}
	if err := checkoutUnchanged(ctx, dir, head); err != nil {
		return structuredFormat("peer clarification requires unchanged exact candidate checkout; use ordinary ready or failed receipt for changes")
	}
	pending, n := kanban.PeerQuestion(expected.Comments)
	if review {
		if reply.Outcome != "ask_peer" || pending != nil || n >= kanban.MaxPeerQuestions {
			return structuredFormat("peer question unavailable or budget exhausted; issue independent verdict or valid blocked receipt")
		}
	} else if reply.Outcome != "answer_peer" || pending == nil || pending.Head != head || len(feedbackIDs) > 0 || len(kanban.DecisionHistory(expected.Comments)) > 0 {
		return structuredFormat("unchanged peer answer unavailable; use ordinary verified development handoff")
	}
	if !review {
		pendingIDs, err := kanban.PendingReworkIDs(expected.Comments)
		if err != nil || len(pendingIDs) > 0 {
			return structuredFormat("outstanding technical blockers must use ordinary verified handoff")
		}
	}
	return nil
}
func peerInstruction(card *kanban.CardDetail, review bool) string {
	pending, n := kanban.PeerQuestion(card.Comments)
	if review {
		return fmt.Sprintf("\nDual-session dialogue contract: Only if a genuine unresolved question prevents an independent verdict, submit_result with exactly {summary: question, result:{outcome:ask_peer}}. The current exact candidate is bound by Slate. Remaining questions: %d. Do not use for known defects (use failed). This is not approval; do not force discussion, repeat passed checks, or fabricate proof.\n", max(0, kanban.MaxPeerQuestions-n))
	}
	if pending != nil {
		return fmt.Sprintf("\nPeer question #%d on candidate %s: %s\nIf no code change is needed, answer with exactly {summary: concise factual answer, result:{outcome:answer_peer}}. If code must change, use ordinary verified ready and explain the answer in its summary. Do not redo existing work.\n", pending.QuestionID, pending.Head, pending.Text)
	}
	return "\nDual-session dialogue contract: no outstanding peer question; use ordinary development receipt.\n"
}
