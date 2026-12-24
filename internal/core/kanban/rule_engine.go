package kanban

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
)

// maxRuleDepth 规则引发的连锁移动最多往下几层：人的操作是第 0 层，规则把任务移走是第 1 层，依此类推。
// 超过就不再触发规则，和"同一条规则一次操作里只执行一次"一起防止规则互相把任务移来移去。
const maxRuleDepth = 3

// ruleRun 是一次操作里规则引擎的运行状态。一次操作指创建一个任务、移动一个任务或完成一次交接。
// 这期间启用的规则只读一次，同一条规则最多执行一次，规则对任务的改动都落在内存里的任务上，
// 由调用方在最后统一保存，所以不管命中几条规则，任务只写一次、版本只加一次。
type ruleRun struct {
	u       *unit
	card    *Card
	rules   []*Rule        // 启用的规则，第一次触发时才读，之后复用
	loaded  bool           // rules 是否已经读过
	ix      *boardIndex    // 判断条件用的小索引，第一次需要时才建
	fired   map[int64]bool // 本次操作里已经执行过的规则
	changed bool           // 规则是否改动了任务本身
}

// newRuleRun 为一个任务的一次操作创建规则引擎的运行状态。
func (u *unit) newRuleRun(card *Card) *ruleRun {
	return &ruleRun{u: u, card: card, fired: make(map[int64]bool)}
}

// fireCreateRules 在新任务已经写库、card.created 事件已经追加之后触发创建类规则。
// 规则真的改了任务字段才保存一次，所以创建出来的任务只有在被规则改过时才是第二版。
func (u *unit) fireCreateRules(ctx context.Context, actor Actor, card *Card) error {
	run := u.newRuleRun(card)
	if err := run.created(ctx); err != nil {
		return err
	}
	if !run.changed {
		return nil
	}
	return u.saveCard(ctx, actor, card)
}

// created 触发创建任务的规则：先是 card_created，再是进入初始列的 card_entered。
func (r *ruleRun) created(ctx context.Context) error {
	for _, kind := range []string{TriggerCardCreated, TriggerCardEntered} {
		if err := r.trigger(ctx, kind, r.card.ColumnID, 0); err != nil {
			return err
		}
	}
	return nil
}

// moved 触发任务换列的规则：先是离开原列的 card_left，再是进入新列的 card_entered。
// depth 是连锁的层数，人的操作传 0，规则引发的移动比引发它的规则深一层。
func (r *ruleRun) moved(ctx context.Context, fromID, toID int64, depth int) error {
	if fromID != toID {
		r.card.ColumnEnteredMS = r.u.now().UnixMilli()
	}
	if err := r.trigger(ctx, TriggerCardLeft, fromID, depth); err != nil {
		return err
	}
	return r.trigger(ctx, TriggerCardEntered, toID, depth)
}

// trigger 按规则的执行顺序，依次执行触发类型和列都匹配、本次操作里还没执行过、条件也满足的规则。
// 连锁超过 maxRuleDepth 层就停下并记一条警告。
// 复杂度是规则数（最多 maxRulesPerBoard）乘以每条规则的动作数（最多 maxRuleActions），
// 连锁的层数又被 maxRuleDepth 限住，所以一次操作的工作量有上限。
func (r *ruleRun) trigger(ctx context.Context, kind string, columnID int64, depth int) error {
	if depth > maxRuleDepth {
		slog.WarnContext(ctx, "规则的连锁超过最大层数，不再触发", "board_id", r.card.BoardID, "card", r.card.Key, "depth", depth)
		return nil
	}
	rules, err := r.enabledRules(ctx)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if !listensTo(rule, kind, columnID) || r.fired[rule.ID] {
			continue
		}
		ok, err := r.conditionHolds(ctx, rule)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		r.fired[rule.ID] = true
		if err := r.execute(ctx, rule, depth); err != nil {
			return err
		}
	}
	return nil
}

// listensTo 判断规则是不是在等这个触发：类型一样，并且规则的列是 0（任意列）或者就是发生事件的这一列。
func listensTo(rule *Rule, kind string, columnID int64) bool {
	return rule.TriggerType == kind && (rule.ColumnID == 0 || rule.ColumnID == columnID)
}

// enabledRules 返回看板里启用的规则，按执行顺序。第一次调用时读库，之后复用。
func (r *ruleRun) enabledRules(ctx context.Context) ([]*Rule, error) {
	if r.loaded {
		return r.rules, nil
	}
	all, err := r.u.rule.ListByBoard(ctx, r.card.BoardID)
	if err != nil {
		return nil, wrapDB("读取规则", err)
	}
	r.rules = slices.DeleteFunc(all, func(rule *Rule) bool { return !rule.Enabled })
	r.loaded = true
	return r.rules, nil
}

// index 返回判断条件用的小索引：看板的列，加上这个任务和它依赖的任务。第一次需要时才建，
// 索引里放的就是内存里的任务，所以条件看到的是触发之后、前面的规则改过的状态。
func (r *ruleRun) index(ctx context.Context) (*boardIndex, error) {
	if r.ix == nil {
		ix, err := r.u.claimIndex(ctx, r.card)
		if err != nil {
			return nil, err
		}
		r.ix = ix
	}
	return r.ix, nil
}

// conditionHolds 判断任务现在是否满足规则的条件，没有条件就是满足。
// 保存时条件已经校验过，所以运行时解析失败只可能是数据被改坏，记一条警告并忽略这条规则，不让用户的操作失败。
func (r *ruleRun) conditionHolds(ctx context.Context, rule *Rule) (bool, error) {
	if rule.Condition == "" {
		return true, nil
	}
	f, err := parseFilter(rule.Condition, buildTerm)
	if err != nil {
		slog.WarnContext(ctx, "规则的条件无法解析，忽略这条规则", "rule_id", rule.ID, "err", err)
		return false, nil
	}
	ix, err := r.index(ctx)
	if err != nil {
		return false, err
	}
	return f.match(r.card, ix), nil
}

// execute 按顺序执行规则的每个动作，并把结果写成一条 automation.fired 事件。
// actions 列出真正生效的动作，skipped 列出因为参数原因无法执行的动作；
// 全是"本来就不需要改动"的空操作时不写事件，免得活动记录被没有意义的条目刷屏。
// 只有数据库错误才会返回错误让整个操作回滚。
func (r *ruleRun) execute(ctx context.Context, rule *Rule, depth int) error {
	done, skipped := []string{}, []string{}
	for _, a := range rule.Actions {
		effect, skip, err := r.apply(ctx, rule, a, depth)
		if err != nil {
			return err
		}
		if effect {
			done = append(done, a.Type)
		}
		if skip != "" {
			skipped = append(skipped, a.Type+"："+skip)
		}
	}
	if len(done) == 0 && len(skipped) == 0 {
		return nil
	}
	return r.u.emit(ctx, AutomationActor(rule.Name), newEvent{
		BoardID: r.card.BoardID, CardID: r.card.ID, Type: EventAutomationFired,
		Payload: map[string]any{
			"key": r.card.Key, "rule_id": rule.ID, "rule": rule.Name, "actions": done, "skipped": skipped,
		},
	})
}

// apply 执行一个动作。effect 表示动作生效了，skip 不为空表示动作无法执行，值是原因。
// 评论和移动列需要读写数据库，单独处理；其余动作只改内存里的任务，改动了就标记 changed，等调用方保存。
func (r *ruleRun) apply(ctx context.Context, rule *Rule, a RuleAction, depth int) (effect bool, skip string, err error) {
	switch a.Type {
	case ActionAddComment:
		_, _, err := r.u.addComment(ctx, AutomationActor(rule.Name), r.card, a.Text, "")
		return err == nil, "", err
	case ActionMoveToColumn:
		return r.move(ctx, rule, a, depth)
	case ActionAddTag:
		return r.addTag(ctx, rule, a.Tag)
	case ActionRemoveTag:
		return r.removeTag(ctx, a.Tag)
	}
	if a.Type == ActionSetHumanOnly && !a.Flag && r.card.Risk != "" && r.card.HumanOnly {
		return false, "风险任务须由人解除审核", nil
	}
	changed, skip := applyFieldAction(r.card, a, r.u.now())
	r.changed = r.changed || changed
	return changed, skip, nil
}

// addTag 执行 add_tag：按文字在标签库里找标签（不区分大小写），没有就新建一个没有颜色的，再加到任务上。
// 任务已经有这个标签什么都不做；任务标签满了或者标签库满了时跳过并说明原因。
func (r *ruleRun) addTag(ctx context.Context, rule *Rule, text string) (effect bool, skip string, err error) {
	ids, added, err := r.u.resolveTagNames(ctx, r.card.BoardID, []string{text}, true)
	if errors.Is(err, ErrInvalidInput) {
		return false, fmt.Sprintf("标签库放不下新标签 %q", text), nil
	}
	if err != nil {
		return false, "", err
	}
	if added {
		if err := r.u.emitTagsUpdated(ctx, AutomationActor(rule.Name), r.card.BoardID); err != nil {
			return false, "", err
		}
	}
	switch {
	case slices.Contains(r.card.TagIDs, ids[0]):
		return false, "", nil
	case len(r.card.TagIDs) >= maxCardTags:
		return false, fmt.Sprintf("任务的标签已经有 %d 个，没有加上 %q", maxCardTags, text), nil
	}
	r.card.TagIDs = append(r.card.TagIDs, ids[0])
	r.changed = true
	return true, "", nil
}

// removeTag 执行 remove_tag：按文字在标签库里找标签，从任务上去掉，其他标签的顺序不变；库里没有这个文字就什么都不做。
func (r *ruleRun) removeTag(ctx context.Context, text string) (effect bool, skip string, err error) {
	ids, _, err := r.u.resolveTagNames(ctx, r.card.BoardID, []string{text}, false)
	if err != nil || len(ids) == 0 {
		return false, "", err
	}
	before := len(r.card.TagIDs)
	r.card.TagIDs = slices.DeleteFunc(r.card.TagIDs, func(id int64) bool { return id == ids[0] })
	changed := len(r.card.TagIDs) != before
	r.changed = r.changed || changed
	return changed, "", nil
}

// move 执行 move_to_column：把任务移到目标列顶部，追加 card.moved 事件（操作者是 system），
// 再以更深一层继续触发离开原列和进入目标列的规则。目标列已经不存在时跳过并说明原因，
// 任务本来就在目标列时什么都不做。规则不动任务的领取：agent 换列和完成交接在进入引擎前已经清掉，
// 人换列时领取保留，规则只管列和位置，所以这里不用再清。
func (r *ruleRun) move(ctx context.Context, rule *Rule, a RuleAction, depth int) (effect bool, skip string, err error) {
	ix, err := r.index(ctx)
	if err != nil {
		return false, "", err
	}
	to, from := ix.columns[a.ColumnID], ix.columns[r.card.ColumnID]
	switch {
	case to == nil:
		return false, "目标列已经不存在", nil
	case from == nil:
		return false, "任务所在的列已经不存在", nil
	case from.ID == to.ID:
		return false, "", nil
	case r.card.PendingAcceptance:
		return false, "已交付，等待人工审核", nil
	case crossesHumanGate(ix.cols, from, to) || (r.card.Risk != "" && r.card.HumanOnly):
		return false, "须经人工审核后移动", nil
	}
	others, err := r.u.cardsExcept(ctx, to.ID, r.card.ID)
	if err != nil {
		return false, "", err
	}
	pos, _, err := r.u.placeCard(ctx, others, topRef(others, true, 0, 0), 0)
	if err != nil {
		return false, "", err
	}
	if from.IsDone && !to.IsDone {
		r.card.DeliveryApproved = false
	}
	r.card.ColumnID, r.card.Position = to.ID, pos
	r.changed = true
	err = r.u.emit(ctx, AutomationActor(rule.Name), newEvent{
		BoardID: r.card.BoardID, CardID: r.card.ID, Type: EventCardMoved,
		Payload: cardPayload(r.card, movedPayload(from, to)),
	})
	if err != nil {
		return false, "", err
	}
	return true, "", r.moved(ctx, from.ID, to.ID, depth+1)
}
