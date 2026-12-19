package mcpapi

import "slate-kanban/internal/core/kanban"

// unclearTaskNotice 是读取或领取时附在结果里的提示，提醒 agent 任务不清楚就先问，别硬做。
// 放在每次返回任务全文的结果里，而不是只写在连接说明里：连接说明会被上下文压缩冲掉，任务结果每次都新鲜。
const unclearTaskNotice = "按已授权范围执行。缺权限时 comment_card 说明，move_card 退回收件箱并继续其他可办任务，不做终端阻塞式提问。"

// cardDetailOut 是返回任务全文的工具（get_card、claim_card）的输出：任务字段保持原样平铺，再多一个 agent_notice。
type cardDetailOut struct {
	leaseInfo
	*kanban.CardDetail
	Notice string `json:"agent_notice"`
}

// withNotice 给任务全文加上"任务不清楚先反馈"的提示。
func withNotice(detail *kanban.CardDetail) cardDetailOut {
	return cardDetailOut{leaseInfo: leaseAt(detail.ClaimExpiresAt), CardDetail: detail, Notice: unclearTaskNotice}
}

// MarshalJSON agent 读任务不需要未读角标，去掉 REST 专有的 unread_count。
func (o cardDetailOut) MarshalJSON() ([]byte, error) {
	type alias cardDetailOut
	return kanban.MarshalJSONOmitField(alias(o), "unread_count")
}
