package kanban

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// 决定、撤销理由和落实证据只保留简短的单行说明，长内容引用原评论。
const maxDecisionText = 500
const decisionLine = "Slate decision: D-"

// DecisionAction 只接收动作和同卡评论编号，确认人始终来自服务端身份。
type DecisionAction struct {
	Action string `json:"action" jsonschema:"confirm 确认、complete 落实、revoke 人工撤销"`
	Ref    int64  `json:"ref" jsonschema:"确认时为同卡原评论编号，其余为决定编号"`
}

// DecisionHistory 按时间回放服务端扩展，普通评论即使模仿格式也不影响状态。复杂度 O(评论总字节数)。
func DecisionHistory(comments []*Comment) map[int64]string {
	pending := map[int64]string{}
	for _, c := range comments {
		a := decisionOf(c)
		switch a.Action {
		case "confirm":
			pending[c.ID] = c.Body
		case "complete", "revoke":
			delete(pending, a.Ref)
		}
	}
	return pending
}

// decisionOf 读取可信事件标记；历史普通评论没有决定信息。
func decisionOf(c *Comment) DecisionAction {
	var meta struct {
		Decision DecisionAction `json:"decision"`
	}
	if c.Ext != "" && json.Unmarshal([]byte(c.Ext), &meta) == nil {
		return meta.Decision
	}
	return DecisionAction{}
}

// Decide 把依据、确认、落实和撤销放在原卡评论时间线上，避免单独维护另一份状态。
func (c Core) Decide(ctx context.Context, actor Actor, id int64, body string, a DecisionAction) (*CommentWriteResult, error) {
	if err := requireWriter(actor); err != nil {
		return nil, err
	}
	body = strings.TrimSpace(body)
	if err := checkLine("决定说明", body, 1, maxDecisionText); err != nil {
		return nil, err
	}
	if reviewLine.MatchString(body) || strings.HasPrefix(body, testPrefix) {
		return nil, invalidf("决定说明不能包含审批或测试指令")
	}
	if a.Ref <= 0 || id <= 0 {
		return nil, invalidf("请提供本卡有效评论编号")
	}
	board, err := c.boardOfCard(ctx, id)
	if err != nil {
		return nil, err
	}
	var result CommentWriteResult
	err = c.run(ctx, board, func(u *unit) error {
		card, err := u.loadCard(ctx, board, id)
		if err != nil {
			return err
		}
		if err := u.allowDecision(ctx, actor, card, a.Action); err != nil {
			return err
		}
		comments, err := u.comment.ListByCard(ctx, id)
		if err != nil {
			return wrapDB("读取决策依据", err)
		}
		if a.Action == "confirm" {
			if !slices.ContainsFunc(comments, func(v *Comment) bool { return v.ID == a.Ref && v.Body != "" && decisionOf(v).Action == "" }) {
				return invalidf("请引用同卡原评论")
			}
		} else if DecisionHistory(comments)[a.Ref] == "" {
			return invalidf("该决定不存在或已处理")
		}
		result.Comment, result.EventSeq, err = u.writeDecision(ctx, actor, card, a, body)
		return err
	})
	return &result, err
}

// allowDecision 人可以确认、落实和撤销。持有者只可在审查时确认、在研发时落实。
func (u *unit) allowDecision(ctx context.Context, actor Actor, card *Card, action string) error {
	if action != "confirm" && action != "complete" && action != "revoke" {
		return invalidf("未知决策操作")
	}
	cols, err := u.column.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return wrapDB("读取当前阶段", err)
	}
	col := columnByID(cols, card.ColumnID)
	if col == nil || col.IsDone {
		return invalidf("只能在交付前处理决定")
	}
	if actor.IsHuman() {
		return nil
	}
	if !actor.IsAgent() || action == "revoke" {
		return requireHuman(actor)
	}
	if err := u.checkCardWritable(actor, card); err != nil {
		return err
	}
	if action == "confirm" && deliveryReviewColumn(col, cols) {
		engineers, err := u.engineer.ListByBoard(ctx, card.BoardID)
		if err != nil {
			return wrapDB("读取审查名册", err)
		}
		for _, e := range engineers {
			if e.ID == card.ClaimEngineerID && e.Kind == EngineerReview {
				return nil
			}
		}
	}
	if action == "complete" && deliveryReviewColumn(columnByID(cols, col.NextColumnID), cols) {
		return nil
	}
	return invalidf("当前阶段不能执行该决策操作")
}

// writeDecision 统一保存动作关联与实际作者，交接失败时随同事务一起回滚。
func (u *unit) writeDecision(ctx context.Context, actor Actor, card *Card, a DecisionAction, body string) (*Comment, int64, error) {
	data, err := json.Marshal(map[string]DecisionAction{"decision": a})
	if err != nil {
		return nil, 0, err
	}
	return u.addComment(ctx, actor, card, body, string(data))
}

// closeDecisions 只在研发交审时接收围栏外的证据行。每项一次索引查找，失败时列出未落实编号。
func (u *unit) closeDecisions(ctx context.Context, actor Actor, card *Card, comments []*Comment, summary string) error {
	pending := DecisionHistory(comments)
	for line := range strings.SplitSeq(reworkText(summary), "\n") {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), decisionLine)
		if !ok {
			continue
		}
		num, evidence, _ := strings.Cut(value, " ")
		id, err := strconv.ParseInt(num, 10, 64)
		if err != nil || pending[id] == "" {
			return invalidf("请核对决定编号，不可重复落实")
		}
		evidence = strings.TrimSpace(evidence)
		if err := checkLine("落实证据", evidence, 1, maxDecisionText); err != nil {
			return err
		}
		if _, _, err := u.writeDecision(ctx, actor, card, DecisionAction{"complete", id}, evidence); err != nil {
			return err
		}
		delete(pending, id)
	}
	if len(pending) > 0 {
		return invalidf("请先落实本卡决定 %v，证据格式为 %s编号 实际结果", slices.Sorted(maps.Keys(pending)), decisionLine)
	}
	return nil
}

// protectDecision 阻止通过删除评论改写已确认决定及其依据。
func (u *unit) protectDecision(ctx context.Context, c *Comment) error {
	comments, err := u.comment.ListByCard(ctx, c.CardID)
	if err != nil {
		return wrapDB("读取决定历史", err)
	}
	if decisionOf(c).Action != "" || slices.ContainsFunc(comments, func(v *Comment) bool { return decisionOf(v).Ref == c.ID }) {
		return invalidf("决策和依据需保留，请通过撤销记录变更")
	}
	return nil
}
