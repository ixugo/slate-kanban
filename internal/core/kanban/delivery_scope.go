package kanban

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"
)

// 关系和待验证项都只用于追踪，不参与调度或依赖解锁。
const (
	maxScopeLinks = 20
	maxOpenChecks = 20
	maxCheckItem  = 200
	maxCheckOwner = 80
)

// DeliveryScope 区分交付范围和验收结论。建卡时可以只关联已有卡。
type DeliveryScope struct {
	// RelatedIDs 只由本机检索写入，不能用它替代依赖、验收或回归归属。
	RelatedIDs   []int64     `json:"related_ids,omitempty"`
	Kind         string      `json:"kind,omitempty" jsonschema:"交接时选 prototype、full、limited 或 integration"`
	FollowUpOf   []int64     `json:"follow_up_of,omitempty"`
	RegressionOf []int64     `json:"regression_of,omitempty"`
	Verifies     []int64     `json:"verifies,omitempty"`
	Unverified   []OpenCheck `json:"unverified,omitempty"`
}

// OpenCheck 把未验证的内容和责任人或承接卡一起保留。
type OpenCheck struct {
	Item  string `json:"item"`
	Owner string `json:"owner"`
}

// checkCoverage 拒绝无归属的遗留项，避免将受限交付误认为完整验收。最多检查 20 项。
func (s DeliveryScope) checkCoverage() error {
	switch s.Kind {
	case "full":
		if len(s.Unverified) > 0 {
			return invalidf("完整交付不能包含未验项")
		}
	case "prototype":
	case "limited", "integration":
		if len(s.Unverified) == 0 {
			return invalidf("受限或待联验交付须列明未验项与归属")
		}
	default:
		return invalidf("交付范围无效")
	}
	if len(s.Unverified) > maxOpenChecks {
		return invalidf("未验项最多 %d 条", maxOpenChecks)
	}
	for _, v := range s.Unverified {
		if err := checkLine("未验项", strings.TrimSpace(v.Item), 1, maxCheckItem); err != nil {
			return err
		}
		if err := checkLine("未验项归属", strings.TrimSpace(v.Owner), 1, maxCheckOwner); err != nil {
			return err
		}
	}
	return nil
}

// setScope 在交接事务内核实同板关系。复用建卡时的关联，避免交接只传范围时丢失来源。
func (u *unit) setScope(ctx context.Context, card *Card, in *DeliveryScope) error {
	if in == nil {
		return nil
	}
	s := *in
	if s.RelatedIDs != nil {
		return invalidf("自动关联由调度器维护")
	}
	if card.ID == 0 {
		if s.Kind != "" || len(s.Unverified) > 0 {
			return invalidf("建卡时只能填写关联任务")
		}
	} else {
		if err := s.checkCoverage(); err != nil {
			return err
		}
		if old := card.DeliveryScope; old != nil {
			s.RelatedIDs = old.RelatedIDs
			if s.FollowUpOf == nil {
				s.FollowUpOf = old.FollowUpOf
			}
			if s.RegressionOf == nil {
				s.RegressionOf = old.RegressionOf
			}
			if s.Verifies == nil {
				s.Verifies = old.Verifies
			}
		}
	}
	count := len(s.FollowUpOf) + len(s.RegressionOf) + len(s.Verifies)
	if count > maxScopeLinks || count == 0 && card.ID == 0 {
		return invalidf("请核对关联任务，最多 %d 张", maxScopeLinks)
	}
	if count > 0 {
		if err := u.checkScopeLinks(ctx, card, s); err != nil {
			return err
		}
	}
	// An explicit relation takes precedence over an automatic link.
	if len(s.RelatedIDs) > 0 && count > 0 {
		s.RelatedIDs = slices.DeleteFunc(slices.Clone(s.RelatedIDs), func(id int64) bool { return s.typedLink(id) })
	}
	card.DeliveryScope = &s
	return nil
}

// checkScopeLinks 一次查询核实所有关联，不把追踪关系当成依赖，复杂度 O(看板任务数 + 关联数)。
func (u *unit) checkScopeLinks(ctx context.Context, card *Card, s DeliveryScope) error {
	all, err := u.card.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return wrapDB("读取关联任务", err)
	}
	available := map[int64]bool{}
	for _, c := range all {
		if c.ID != card.ID && c.ArchivedAt == nil {
			available[c.ID] = true
		}
	}
	for _, ids := range [][]int64{s.FollowUpOf, s.RegressionOf, s.Verifies} {
		for _, id := range ids {
			if !available[id] {
				return invalidf("关联任务必须是同板未归档任务，不可重复或关联自身")
			}
			delete(available, id)
		}
	}
	return nil
}

// clearScope 退回时清除本轮结论，保留建立任务时的关联。
func (c *Card) clearScope() {
	if s := c.DeliveryScope; s != nil {
		c.DeliveryScope = &DeliveryScope{RelatedIDs: s.RelatedIDs, FollowUpOf: s.FollowUpOf, RegressionOf: s.RegressionOf, Verifies: s.Verifies}
		if len(s.FollowUpOf)+len(s.RegressionOf)+len(s.Verifies)+len(s.RelatedIDs) == 0 {
			c.DeliveryScope = nil
		}
	}
}

// dropScopeLink 删除原卡时同步清除悬空关系。
func (c *Card) dropScopeLink(id int64) bool {
	s := c.DeliveryScope
	if s == nil {
		return false
	}
	for _, links := range []*[]int64{&s.FollowUpOf, &s.RegressionOf, &s.Verifies, &s.RelatedIDs} {
		if i := slices.Index(*links, id); i >= 0 {
			*links = slices.Delete(*links, i, i+1)
			return true
		}
	}
	return false
}

// SplitDeliveryScope 线性扫描宿主的交付摘要，只读取围栏外最后一行，不把正文示例写入卡片。
func SplitDeliveryScope(summary string) (string, *DeliveryScope, error) {
	const marker = "Slate scope:"
	lines := strings.Split(strings.TrimSpace(summary), "\n")
	last := len(lines) - 1
	if !strings.HasPrefix(lines[last], marker) || !slices.Contains(plainCommentLines(lines), last) {
		return summary, nil, nil
	}
	var scope DeliveryScope
	if last == 0 || json.Unmarshal([]byte(strings.TrimPrefix(lines[last], marker)), &scope, json.RejectUnknownMembers(true)) != nil {
		return "", nil, invalidf("交付范围需要使用独立末行的 JSON 对象")
	}
	if err := scope.checkCoverage(); err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(strings.Join(lines[:last], "\n")), &scope, nil
}

func (s DeliveryScope) typedLink(id int64) bool {
	return slices.Contains(s.FollowUpOf, id) || slices.Contains(s.RegressionOf, id) || slices.Contains(s.Verifies, id)
}

// LinkRelatedCards merges the selected snapshot IDs with live, same-board cards.
// The actor must still hold the same lease and task inputs must be unchanged.
func (c Core) LinkRelatedCards(ctx context.Context, actor Actor, expected *CardDetail, ids []int64) (*Card, error) {
	if err := requireAgent(actor); err != nil {
		return nil, err
	}
	var saved *Card
	err := c.run(ctx, expected.BoardID, func(u *unit) error {
		card, err := u.loadCard(ctx, expected.BoardID, expected.ID)
		if err != nil {
			return err
		}
		if err = u.checkCardWritable(actor, card); err != nil {
			return err
		}
		if card.ClaimEngineerID != expected.ClaimEngineerID || card.Version != expected.Version || card.ColumnID != expected.ColumnID {
			return ErrCardVersionConflict
		}
		comments, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return wrapDB("读取任务评论", err)
		}
		if !slices.EqualFunc(comments, expected.Comments, func(a, b *Comment) bool { return a.ID == b.ID && a.Body == b.Body }) {
			return ErrCardVersionConflict
		}
		all, err := u.card.ListByBoard(ctx, card.BoardID)
		if err != nil {
			return wrapDB("读取关联任务", err)
		}
		available := make(map[int64]bool, len(all))
		for _, other := range all {
			if other.BoardID == card.BoardID && other.ID != card.ID && other.ArchivedAt == nil {
				available[other.ID] = true
			}
		}
		var scope DeliveryScope
		if card.DeliveryScope != nil {
			scope = *card.DeliveryScope
		}
		for _, id := range scope.RelatedIDs {
			delete(available, id)
		}
		before := len(scope.RelatedIDs)
		for _, id := range ids {
			if available[id] && !scope.typedLink(id) {
				scope.RelatedIDs = append(scope.RelatedIDs, id)
				delete(available, id)
			}
		}
		saved = card
		if len(scope.RelatedIDs) == before {
			return nil
		}
		card.DeliveryScope = &scope
		return u.saveCardChange(ctx, actor, card, EventCardUpdated, map[string]any{"fields": []string{"delivery_scope"}})
	})
	return saved, err
}
