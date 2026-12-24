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
	// RelatedIDs 兼容旧版本的本机关联数据，不能用它替代依赖、验收或回归归属。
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
		s = scopeWithPrior(card, s)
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

// scopeWithPrior merges explicit typed links exactly as the handoff does:
// null retains old links, [] clears them. It never mutates the input/card.
func scopeWithPrior(card *Card, s DeliveryScope) DeliveryScope {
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
	return s
}

type scopeField struct {
	name string
	ids  []int64
}

func scopeFields(s DeliveryScope) []scopeField {
	return []scopeField{{"follow_up_of", s.FollowUpOf}, {"regression_of", s.RegressionOf}, {"verifies", s.Verifies}}
}

func scopeLinkCount(s DeliveryScope) int {
	return len(s.FollowUpOf) + len(s.RegressionOf) + len(s.Verifies)
}

// ValidateDeliveryScopeLinkShape checks effective typed links. The read-only
// board preflight and authoritative transaction then check membership.
func ValidateDeliveryScopeLinkShape(card *Card, scope *DeliveryScope) error {
	if scope == nil {
		return nil
	}
	return checkScopeShape(card, scopeWithPrior(card, *scope))
}

func checkScopeShape(card *Card, s DeliveryScope) error {
	if scopeLinkCount(s) > maxScopeLinks {
		return invalidf("delivery_scope: 最多关联 %d 张任务卡", maxScopeLinks)
	}
	seen := map[int64]bool{}
	for _, field := range scopeFields(s) {
		for i, id := range field.ids {
			var problem string
			switch {
			case id <= 0:
				problem = "必须填正整数任务卡 id"
			case id == card.ID:
				problem = "不能关联自身任务卡"
			case seen[id]:
				problem = "关联任务卡 ID 不能重复（包括其他关联字段）"
			}
			if problem != "" {
				return invalidf("delivery_scope.%s[%d]=%d：%s。请使用同板未归档任务的 id；没有真实关联请填 []。", field.name, i, id, problem)
			}
			seen[id] = true
		}
	}
	return nil
}

// checkScopeLinks 一次查询核实所有关联，不把追踪关系当成依赖，复杂度 O(看板任务数 + 关联数)。
func (u *unit) checkScopeLinks(ctx context.Context, card *Card, s DeliveryScope) error {
	all, err := u.card.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return wrapDB("读取关联任务", err)
	}
	return validateScopeLinks(card, s, all, nil)
}

// ValidateDeliveryScopeLinks is the read-only preflight used while the original
// Agent session is alive. The write transaction rechecks the same exact rule.
func (c Core) ValidateDeliveryScopeLinks(ctx context.Context, card *CardDetail, scope *DeliveryScope) error {
	if scope == nil {
		return nil
	}
	effective := scopeWithPrior(card.Card, *scope)
	if scopeLinkCount(effective) == 0 {
		return nil
	}
	if err := checkScopeShape(card.Card, effective); err != nil {
		return err
	}
	all, err := c.store.Card().ListByBoard(ctx, card.BoardID)
	if err != nil {
		return wrapDB("读取关联任务", err)
	}
	return validateScopeLinks(card.Card, effective, all, card.Comments)
}

func validateScopeLinks(card *Card, s DeliveryScope, all []*Card, comments []*Comment) error {
	if err := checkScopeShape(card, s); err != nil {
		return err
	}
	available := map[int64]bool{}
	for _, c := range all {
		if c.BoardID == card.BoardID && c.ID != card.ID && c.ArchivedAt == nil {
			available[c.ID] = true
		}
	}
	for _, field := range scopeFields(s) {
		for i, id := range field.ids {
			if available[id] {
				continue
			}
			commentHint := ""
			if slices.ContainsFunc(comments, func(c *Comment) bool { return c.ID == id }) {
				commentHint = "该 ID 是当前任务的评论 ID，不是任务卡 ID。"
			}
			return invalidf("delivery_scope.%s[%d]=%d：不是本看板有效的未归档任务卡 ID。%s请使用 get_card/list_cards 返回的任务 id（不是卡号、评论 id）；没有真实关联请填 []，null 保留原有关联。", field.name, i, id, commentHint)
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

// ValidateDeliveryScopeCoverage is the desktop receipt's read-only shape
// check. The authoritative setScope transaction still verifies board links.
func ValidateDeliveryScopeCoverage(scope *DeliveryScope) error {
	if scope == nil {
		return nil
	}
	if scope.RelatedIDs != nil {
		return invalidf("自动关联由调度器维护")
	}
	if len(scope.FollowUpOf)+len(scope.RegressionOf)+len(scope.Verifies) > maxScopeLinks {
		return invalidf("请核对关联任务，最多 %d 张", maxScopeLinks)
	}
	return scope.checkCoverage()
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
