package mcpapi

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

type cardReceiptIn struct {
	CardID     int64           `json:"card_id"`
	Version    int64           `json:"version"`
	EngineerID int64           `json:"engineer_id"`
	Feedback   string          `json:"feedback_digest"`
	Receipt    json.RawMessage `json:"receipt"`
	Base       string          `json:"base,omitempty"`
	Head       string          `json:"head,omitempty"`
}

func cardReceiptSchema(review bool) json.RawMessage {
	props := map[string]any{
		"card_id":         map[string]any{"type": "integer", "minimum": 1},
		"version":         map[string]any{"type": "integer", "minimum": 1},
		"engineer_id":     map[string]any{"type": "integer", "minimum": 0},
		"feedback_digest": map[string]any{"type": "string", "minLength": 32, "maxLength": 32},
		"receipt":         StructuredReceiptSchema(review),
	}
	if review {
		for _, k := range []string{"base", "head"} {
			props[k] = map[string]any{"type": "string", "description": "Exact reviewed full Git SHA; omit for no-code or non-passing receipts."}
		}
	}
	raw, err := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "required": []string{"card_id", "version", "engineer_id", "feedback_digest", "receipt"}, "properties": props})
	if err != nil {
		panic(err)
	}
	return raw
}

type cardReceiptKey struct {
	actor                 string
	id, version, engineer int64
}
type cardReceiptAttempt struct {
	mu         sync.Mutex
	failures   int
	sawFailure bool
	accepted   bool
}

func (a API) registerCardReceiptTools(s *mcp.Server) {
	// The registry belongs to this native MCP session, not the entire server.
	// Same-session corrections are bounded and cannot turn a seen failure into pass.
	var registry sync.Map
	for _, role := range []struct {
		name   string
		review bool
	}{{"submit_development_receipt", false}, {"submit_review_receipt", true}} {
		s.AddTool(&mcp.Tool{Name: role.name, InputSchema: cardReceiptSchema(role.review), Annotations: kindWrite.annotations(), Description: "提交当前任务的角色结构化回执。使用 get_card(delta=true) 的 version、claim_engineer_id、feedback_digest；不得用新的领取冒充旧任务回执。screenshots.filename 在此入口填写 upload_image 返回的 token（不是路径）。格式不合格仅在原会话纠正，不重做研发/审查；权限、版本、实际证据失败不能当格式重试。审批通过不自动合并，返回 approval，后续走现有 merge_card/finish_card。"}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			actor, err := requestActor(req)
			if err != nil {
				return cardReceiptToolError(toolError(ctx, err).Error()), nil
			}
			var in cardReceiptIn
			if err := jsonv2.Unmarshal(req.Params.Arguments, &in, jsonv2.RejectUnknownMembers(true)); err != nil {
				return cardReceiptToolError(toolError(ctx, kanban.ErrInvalidInput.WithMsg("回执封装不正确: "+err.Error())).Error()), nil
			}
			// Do not allocate correction state for forged or stale card identities.
			card, err := a.core.GetCardDetail(ctx, in.CardID)
			if err != nil {
				return cardReceiptToolError(toolError(ctx, err).Error()), nil
			}
			if !actor.IsAgent() || !card.ClaimActive || card.ClaimedBy != actor.Name || card.ClaimEngineerID != in.EngineerID {
				return cardReceiptToolError(toolError(ctx, kanban.ErrNotHolder).Error()), nil
			}
			if card.Version != in.Version || kanban.DispatchFeedbackDigest(card.Comments, actor.Name) != in.Feedback {
				return cardReceiptToolError(toolError(ctx, kanban.ErrCardVersionConflict).Error()), nil
			}
			key := cardReceiptKey{actor.Name, in.CardID, in.Version, in.EngineerID}
			val, _ := registry.LoadOrStore(key, &cardReceiptAttempt{})
			attempt := val.(*cardReceiptAttempt)
			attempt.mu.Lock()
			defer attempt.mu.Unlock()
			if attempt.accepted {
				return cardReceiptToolError("already accepted; read the current card before continuing"), nil
			}
			if attempt.failures >= kanban.ValidationGuardAttempts {
				return cardReceiptToolError("receipt_format: original receipt and three corrections exhausted; stop ordinary execution and read guard state"), nil
			}
			// Count only server-observed deterministic validations of the
			// exact active lease, never a supplied counter, stale identity,
			// provider failure, permission problem or actual technical failure.
			reject := func(problem string) *mcp.CallToolResult {
				attempt.failures++
				if attempt.failures < kanban.ValidationGuardAttempts {
					return cardReceiptToolError(fmt.Sprintf("%s (validation %d/%d). Correct in the same conversation; do not repeat finished work.", problem, attempt.failures, kanban.ValidationGuardAttempts))
				}
				parkErr := a.core.ParkValidationGuard(ctx, actor, in.CardID, kanban.ParkValidationGuardInput{Version: in.Version, EngineerID: in.EngineerID, FeedbackDigest: in.Feedback, Problem: problem, Attempts: attempt.failures})
				if parkErr != nil {
					return cardReceiptToolError(problem + "; correction exhausted; guard transition rejected: " + toolError(ctx, parkErr).Error())
				}
				return cardReceiptToolError(problem + "; fourth validation rejected; task frozen for independent scheduling guard, original lease released. Stop this ordinary run.")
			}
			if role.review && ReceiptObservedFailedOutcome(in.Receipt) {
				attempt.sawFailure = true
			}
			if attempt.sawFailure {
				reply, _ := ParseStructuredReceipt(in.Receipt, role.review)
				if reply.Outcome == "passed" {
					return reject("receipt_format: an observed failed result cannot be changed to passed in the same run"), nil
				}
			}
			out, err := a.submitCardReceipt(ctx, actor, in, role.review)
			if err != nil {
				problem := toolError(ctx, err).Error()
				if strings.Contains(problem, "receipt_format:") {
					return reject(problem), nil
				}
				return cardReceiptToolError(problem), nil
			}
			if result, ok := out.(map[string]any); !ok || result["handoff"] != false {
				attempt.accepted = true
				if result, ok := out.(map[string]any); !ok || result["merge_required"] != true {
					registry.Delete(key)
				}
			}
			raw, _ := json.Marshal(out)
			return &mcp.CallToolResult{StructuredContent: out, Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, nil
		})
	}
}

func cardReceiptToolError(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}
}

func receiptInputError(err error) error {
	var format *ReceiptFormatError
	if errors.As(err, &format) {
		return kanban.ErrInvalidInput.WithMsg("receipt_format: " + err.Error())
	}
	if errors.Is(err, ErrReceiptSize) || errors.Is(err, ErrReceiptObservationLimit) {
		return kanban.ErrInvalidInput.WithMsg(err.Error())
	}
	return err
}

func (a API) submitCardReceipt(ctx context.Context, actor kanban.Actor, in cardReceiptIn, review bool) (any, error) {
	if !actor.IsAgent() {
		return nil, kanban.ErrNotHolder
	}
	card, err := a.core.GetCardDetail(ctx, in.CardID)
	if err != nil {
		return nil, err
	}
	if !card.ClaimActive || card.ClaimedBy != actor.Name || card.ClaimEngineerID != in.EngineerID {
		return nil, kanban.ErrNotHolder
	}
	if in.Version != card.Version || in.Feedback != kanban.DispatchFeedbackDigest(card.Comments, actor.Name) {
		return nil, kanban.ErrCardVersionConflict
	}
	board, err := a.core.GetBoard(ctx, card.BoardID)
	if err != nil {
		return nil, err
	}
	var current, dev, target *kanban.Column
	for _, col := range board.Columns {
		if col.ID == card.ColumnID {
			current = col
		}
		if col.WorkflowStage == "development" || col.WorkflowStage == "" && (col.Name == "进行中" || strings.EqualFold(col.Name, "in progress") || col.Name == "進行中" || col.Name == "진행 중") {
			dev = col
		}
	}
	if current == nil || dev == nil || card.Waiting || card.Done || card.PendingAcceptance {
		return nil, kanban.ErrInvalidInput.WithMsg("任务阶段或依赖不允许交接")
	}
	for _, col := range board.Columns {
		if col.ID == current.NextColumnID {
			target = col
		}
	}
	if review {
		if current.ID != dev.NextColumnID || target == nil || !target.IsDone {
			return nil, kanban.ErrInvalidInput.WithMsg("必须在审查列")
		}
	} else if current.ID != dev.ID || target == nil || target.IsDone || target.WorkflowStage != "" && target.WorkflowStage != "review" {
		return nil, kanban.ErrInvalidInput.WithMsg("必须在研发列并交接到审查列")
	}
	if len(board.Engineers) > 0 {
		valid := false
		for _, e := range board.Engineers {
			if e.ID == in.EngineerID && (e.Kind == kanban.EngineerReview) == review {
				valid = true
				break
			}
		}
		if !valid {
			return nil, kanban.ErrNotHolder
		}
	}
	if review {
		round, _ := kanban.ReviewBatch(card.Comments)
		in.Receipt, err = NormalizeCompactReviewBlockers(in.Receipt, round)
		if err != nil {
			return nil, receiptInputError(err)
		}
	}
	reply, err := ParseStructuredReceipt(in.Receipt, review)
	if err != nil {
		return nil, receiptInputError(err)
	}
	if err := ValidateStructuredAgainstCard(reply, card, review); err != nil {
		return nil, receiptInputError(err)
	}
	if err := ValidateStructuredScopeLinks(ctx, a.core, reply, card, review); err != nil {
		return nil, receiptInputError(err)
	}
	if err := ValidateStructuredRootCauseProof(ctx, a.core, actor, reply, card, review); err != nil {
		return nil, receiptInputError(err)
	}
	// Guardian has already uploaded files; substitute only the exact validated token
	// placeholders generated by the renderer. Core still validates ownership, freshness,
	// previous use, and actual required screenshot evidence in its transaction.
	for _, shot := range reply.Structured.Screenshots {
		if !validAttachmentToken(shot.Filename) {
			return nil, kanban.ErrInvalidInput.WithMsg("receipt_format: screenshots.filename 必须填 upload_image token")
		}
		item, _, err := a.core.GetAttachment(ctx, shot.Filename)
		if err != nil {
			return nil, err
		}
		// Unreferenced upload staging is not yet board-bound; commitImages binds it transactionally.
		if item.BoardID != 0 && item.BoardID != card.BoardID {
			return nil, kanban.ErrInvalidInput.WithMsg("截图不属于此看板")
		}
		reply.Summary = strings.ReplaceAll(reply.Summary, "(slate-upload:"+shot.Filename+")", "(/api/v1/attachments/"+shot.Filename+")")
	}
	switch reply.Outcome {
	case "ready", "reported":
		for _, item := range reply.Structured.TaskItems {
			if !item.Done {
				return nil, kanban.ErrInvalidInput.WithMsg("存在未完成的实际任务项，不得交审")
			}
		}
		// Git commit/target are prepared by the existing manual workflow. This tool
		// never publishes or modifies branches; existing Core guards remain active.
		desc := receiptTaskDescription(card.Description, reply.Items)
		r, err := a.core.FinishCard(ctx, actor, card.ID, kanban.FinishCardInput{Description: &desc, RequireScope: true, Summary: reply.Summary, DeliveryScope: reply.DeliveryScope, Replies: reply.Replies, DecisionReplies: receiptDecisions(reply), ColumnID: target.ID, Version: &in.Version, HumanDigest: kanban.HumanDigest(card.Comments), DispatchFeedbackDigest: in.Feedback, Top: true})
		if err != nil {
			return nil, err
		}
		return writeResult(r.Card), nil
	case "failed":
		kind := *reply.Structured.ReturnKind
		move := kanban.MoveCardInput{ColumnID: dev.ID, ReturnReason: kind, Top: true, ExpectedVersion: &in.Version, DispatchFeedbackDigest: in.Feedback, FailedReview: &kanban.FailedReview{Summary: reply.Summary, Blockers: reply.Structured.Blockers, DependencyIDs: reply.Structured.DependencyIDs, FailureKeys: reply.Structured.FailureKeys, RootCauseEvidence: reply.Structured.RootCauseEvidence, RootCauseTestID: reply.Structured.RootCauseTestID}}
		if kind == "correction" && a.local.Correction != nil {
			move.Correction = a.local.Correction(ctx, actor, card.ID)
		}
		r, err := a.core.MoveCard(ctx, actor, card.ID, move)
		if err != nil {
			return nil, err
		}
		return writeResult(r), nil
	case "passed":
		if card.Branch != "" {
			if !validFullSHA(in.Base) || !validFullSHA(in.Head) || in.Base == in.Head || len(reply.Structured.Regression) == 0 {
				return nil, kanban.ErrInvalidInput.WithMsg("receipt_format: 审批需要实际完整起止 SHA 与回归声明")
			}
			// Existing local merge gate independently verifies scope against Git.
			items := reply.Items
			trustedLocal := false
			if a.local.VerifyReviewReceipt != nil {
				resolved, err := a.local.VerifyReviewReceipt(ctx, actor, card.ID, in.Base, in.Head, reply.Structured.Regression)
				if err != nil {
					return nil, err
				}
				items = RegressionLines(resolved)
				trustedLocal = true
			} else {
				for _, entry := range reply.Structured.Regression {
					if entry.Kind == "auto" {
						return nil, kanban.ErrInvalidInput.WithMsg("receipt_format: regression_paths requires the registered local Git host; use the existing verified legacy regression handoff when unavailable")
					}
				}
			}
			summary := reply.Summary + "\n\n" + items + "\n\nSlate review: " + in.Base[:6] + ".." + in.Head[:6]
			written, err := a.core.AddFencedReviewApproval(ctx, actor, card.ID, summary, in.Version, in.EngineerID, in.Feedback, in.Base, in.Head, trustedLocal)
			if err != nil {
				return nil, err
			}
			return map[string]any{"approval": written.ID, "version": in.Version, "base": in.Base, "reviewed_head": in.Head, "merge_required": true}, nil
		}
		if in.Base != "" || in.Head != "" {
			return nil, kanban.ErrInvalidInput
		}
		input := kanban.FinishCardInput{NoCode: true, Summary: reply.Summary, Version: &in.Version, ColumnID: target.ID, DispatchFeedbackDigest: in.Feedback, HumanDigest: kanban.HumanDigest(card.Comments), Top: true}
		if a.local.Verified != nil {
			note, err := a.local.Verified(ctx, actor, card.ID, input)
			if err != nil {
				return nil, err
			}
			if note != "" {
				input.Summary += "\n\n" + note
			}
		}
		r, err := a.core.FinishCard(ctx, actor, card.ID, input)
		if err != nil {
			return nil, err
		}
		return writeResult(r.Card), nil
	case "waiting", "blocked", "continue":
		// Progress receipt is explicitly not a handoff. The scheduler decides whether
		// to continue in the same session, create dependencies or release.
		return map[string]any{"outcome": reply.Outcome, "handoff": false, "summary": reply.Summary}, nil
	default:
		return nil, fmt.Errorf("unexpected validated receipt")
	}
}

func receiptDecisions(reply ReceiptReply) []kanban.DecisionReply {
	if reply.Structured.Decisions == nil {
		return []kanban.DecisionReply{}
	}
	return reply.Structured.Decisions
}
func validAttachmentToken(token string) bool { return len(token) == 32 && allLowerHex(token) }
func validFullSHA(sha string) bool           { return (len(sha) == 40 || len(sha) == 64) && allLowerHex(sha) }
func allLowerHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Use the established generated section markers. Only replace the trailing
// machine-owned section, never another checklist written by a person.
func receiptTaskDescription(description, items string) string {
	const start = "\n\n<!-- slate-delivered-task-items:start -->\n"
	const end = "\n<!-- slate-delivered-task-items:end -->"
	if i := strings.LastIndex(description, start); i >= 0 && strings.HasSuffix(description, end) {
		section := description[i+len(start) : len(description)-len(end)]
		for _, heading := range []string{"任务项", "任務項", "Task items", "タスク項目"} {
			checklist, ok := strings.CutPrefix(section, "## "+heading+"\n\n")
			if !ok {
				continue
			}
			valid := strings.TrimSpace(checklist) != ""
			for line := range strings.Lines(checklist) {
				if line != "" && !strings.HasPrefix(line, "- [x] ") && !strings.HasPrefix(line, "- [X] ") {
					valid = false
					break
				}
			}
			if valid {
				description = description[:i]
				break
			}
		}
	}
	return description + start + "## 任务项\n\n" + items + end
}
