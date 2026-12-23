package mcpapi

import (
	"time"

	"slate-kanban/internal/core/kanban"
)

// unclearTaskNotice 是读取或领取时附在结果里的提示，提醒 agent 任务不清楚就先问，别硬做。
// 放在每次返回任务全文的结果里，而不是只写在连接说明里：连接说明会被上下文压缩冲掉，任务结果每次都新鲜。
const unclearTaskNotice = "按已授权范围执行。缺权限时 comment_card 说明，move_card 退回收件箱并继续其他可办任务，不做终端阻塞式提问。"

// cardDetailOut 是返回任务全文的工具（get_card、claim_card）的输出：任务字段保持原样平铺，再多一个 agent_notice。
type cardDetailOut struct {
	leaseInfo
	taskContext
	Notice string `json:"agent_notice"`
}

// withNotice 给任务全文加上"任务不清楚先反馈"的提示。
func withNotice(detail *kanban.CardDetail) cardDetailOut {
	return cardDetailOut{leaseInfo: leaseAt(detail.ClaimExpiresAt), taskContext: taskOf(detail), Notice: unclearTaskNotice}
}

// Comments are immutable and scoped to the enclosing card. Use exactly the
// same representation for snapshots, prefix fingerprints and additions.
type commentInfo struct {
	ID         int64     `json:"id"`
	AuthorKind string    `json:"author_kind"`
	Author     string    `json:"author"`
	Body       string    `json:"body"`
	Ext        string    `json:"ext,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

func commentsOf(rows []*kanban.Comment) []commentInfo {
	out := make([]commentInfo, len(rows))
	for i, c := range rows {
		out[i] = commentInfo{c.ID, c.AuthorKind, c.Author, c.Body, c.Ext, c.CreatedAt}
	}
	return out
}

type taskContext struct {
	*kanban.CardDetail
	Comments []commentInfo `json:"comments"`
	// Shadow REST-only fields without changing the underlying card.
	UnreadCount *int     `json:"unread_count,omitempty"`
	Position    *float64 `json:"position,omitempty"`
}

func taskOf(d *kanban.CardDetail) taskContext {
	return taskContext{CardDetail: d, Comments: commentsOf(d.Comments)}
}
