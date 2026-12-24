package kanban

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// FailedReview is written only as part of an actual technical return. Historical
// comments with no outcome (including old desktop review markers) are ambiguous.
type FailedReview struct {
	Summary           string              `json:"summary" jsonschema:"本轮失败证据；旧客户端可在正文列出 - [ ] Rn-01 阻塞 问题"`
	Blockers          []ReworkItem        `json:"blockers,omitempty" jsonschema:"结构化阻塞项，不能和正文阻塞行混用"`
	DependencyIDs     []int64             `json:"dependency_ids,omitempty" jsonschema:"本卡需要等待交付的同看板现有任务 ID，只追加依赖，不修改其他卡"`
	FailureKeys       []string            `json:"failure_keys,omitempty" jsonschema:"与 blockers 对应的一组稳定故障特征键，例如 upload.timeout；同一故障在各轮沿用原键，不包含轮次、日志时间或提交号"`
	RootCauseEvidence string              `json:"root_cause_evidence,omitempty" jsonschema:"本轮新增且实际观察的根因定位证据，不要重复旧证据"`
	RootCauseTestID   string              `json:"root_cause_test_id,omitempty" jsonschema:"新增根因定位证据对应的本轮 start_test_run/finish_test_run 返回的实际运行 UUID；不能使用自报测试行或自定义测试 ID"`
	History           string              `json:"history,omitempty" jsonschema:"旧客户端兼容字段；服务自动归档旧报告并保留原证据"`
	DesktopMarker     string              `json:"-"`
	GuardProfile      *ReviewGuardProfile `json:"-"`
}

type failureMeta struct {
	Round   int    `json:"failed_review_round"`
	Desktop string `json:"desktop_marker,omitempty"`
}

// ReviewBatch counts trusted failure rounds even when they carry screenshots,
// checkpoints or confirmed decisions. Folding never destroys the original row.
func ReviewBatch(rows []*Comment) (int, []*Comment) {
	round := 0
	var active []*Comment
	index := reportIndex(rows)
	for _, row := range rows {
		var meta failureMeta
		if row.AuthorKind != string(ActorAgent) || row.Body == "" || json.Unmarshal([]byte(row.Ext), &meta) != nil || meta.Round <= 0 {
			continue
		}
		round = max(round, meta.Round)
		if m, ok := reportMetadata(row); ok && m.Round > 0 && !archivedReportTarget(row, index) {
			active = append(active, row)
		}
	}
	if len(active)+1 < 3 {
		return round + 1, nil
	}
	slices.SortFunc(active, func(a, b *Comment) int { return cmp.Compare(a.ID, b.ID) })
	return round + 1, active
}

// Deterministic index only; no extra model invocation and no invented verdict.
func reviewHistoryIndex(rows, old []*Comment) string {
	if len(old) == 0 {
		return ""
	}
	pending, err := PendingReworkIDs(rows)
	var b strings.Builder
	b.WriteString("历史审查证据（原评论、测试和截图保留，可展开查询）：")
	if err == nil && len(pending) > 0 {
		b.WriteString("\n历史仍待回应（按原编号）：")
		b.WriteString(strings.Join(pending[:min(len(pending), 64)], "、"))
		if len(pending) > 64 {
			fmt.Fprintf(&b, "；另有 %d 项，按原评论查询", len(pending)-64)
		}
	}
	for i, row := range old {
		if i >= 8 {
			fmt.Fprintf(&b, "\n另有 %d 条历史报告，可展开查看。", len(old)-i)
			break
		}
		fmt.Fprintf(&b, "\n- 评论 ID %d", row.ID)
		var meta reworkMeta
		if err != nil || json.Unmarshal([]byte(row.Ext), &meta) != nil || meta.State != "blocked" {
			continue
		}
		var ids, responded []string
		for id := range meta.Items {
			if slices.Contains(pending, id) {
				ids = append(ids, id)
			} else {
				responded = append(responded, id)
			}
		}
		slices.Sort(ids)
		slices.Sort(responded)
		if len(ids) > 0 {
			b.WriteString("；待回应：" + strings.Join(ids, "、"))
		}
		if len(responded) > 0 {
			b.WriteString("；已提交返工回应：" + strings.Join(responded, "、"))
		}
	}
	return b.String()
}

func (u *unit) recordFailure(ctx context.Context, actor Actor, card *Card, in *MoveCardInput) error {
	f := in.FailedReview
	if !actor.IsAgent() || !claimActive(card, u.now()) || card.ClaimedBy != actor.Name || in.ReturnReason == "" || in.ReturnReason == "waiting" {
		return ErrNotHolder
	}
	rows, err := u.comment.ListByCard(ctx, card.ID)
	if err != nil {
		return err
	}
	round, old := ReviewBatch(rows)
	body := strings.TrimSpace(f.Summary)
	if err = ValidateFailedReviewReceiptWithBlockers(body, in.ReturnReason == "correction", f.Blockers); err != nil {
		return err
	}
	body, err = u.prepareFailedReview(ctx, actor, card, rows, round, in.ReturnReason, body, f)
	if err != nil {
		return err
	}
	index := reviewHistoryIndex(rows, old)
	if index != "" {
		candidate := body + "\n\n" + index
		rendered := candidate
		if f.Blockers != nil {
			// The optional history index may not consume the budget reserved
			// for actual new structured blockers.
			rendered, err = renderRework(candidate, f.Blockers, "- [ ] ", " 阻塞 ")
		}
		if err == nil && utf8.RuneCountInString(rendered) <= maxCommentLen-2000 {
			body = candidate
		}
	}
	ext, _ := json.Marshal(failureMeta{round, f.DesktopMarker})
	body, metadata, err := u.markReviewBlockers(ctx, card, body, string(ext), f.Blockers)
	if err != nil {
		return err
	}
	comment, _, err := u.addComment(ctx, actor, card, body, metadata)
	if err != nil {
		return err
	}
	if in.Correction != nil {
		proof := *in.Correction
		proof.Evidence = comment.ID
		in.Correction = &proof
	}
	ids := make([]int64, 0, len(old))
	for _, row := range old {
		ids = append(ids, row.ID)
	}
	return u.foldReports(ctx, comment, ids)
}
