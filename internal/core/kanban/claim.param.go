package kanban

// ClaimCardInput 是领取任务的入参。LeaseMinutes 是租约时长（分钟），0 表示用默认值。
type ClaimCardInput struct {
	// FreshOnly 供新派发排除有效租约，防止同名会话重复开工。
	FreshOnly    bool `json:"-" form:"-"`
	LeaseMinutes int  `json:"lease_minutes"`
	// EngineerID 是由哪位工程师承担这次领取，0 表示由服务端挑：优先绑定成员，忙则选同岗位空闲成员；无绑定时随机挑空闲成员。
	EngineerID int64 `json:"engineer_id"`
	// DesktopDispatch 由桌面调度设置，只领取空闲任务，并在事件中保存工程师名称。
	DesktopDispatch bool `json:"-" form:"-"`
	// RenewOnly 由桌面心跳设置，只续当前工程师的有效租约。
	RenewOnly bool `json:"-" form:"-"`
}

// NextCardInput 是取下一张卡的入参，租约时长的含义同 ClaimCardInput。
type NextCardInput struct {
	// FreshOnly 供新派发排除有效租约，防止同名会话重复开工。
	FreshOnly    bool    `json:"-" form:"-"`
	ColumnID     int64   `json:"column_id"`            // 与 ColumnIDs 二选一；普通领取必须指定单列。
	ColumnIDs    []int64 `json:"column_ids,omitempty"` // 仅 FreshOnly：同一看板、同一自动化角色的列一起排序。
	LeaseMinutes int     `json:"lease_minutes"`
	EngineerID   int64   `json:"engineer_id"`
}

// FinishCardInput 是完成交接的入参。Summary 是必填的工作总结，会作为评论写在任务下；
// Branch 和 URL 为空表示不改；ColumnID 为 0 表示移到当前列设置的下一列。
type FinishCardInput struct {
	PeerRepair    *PeerDialogue  `json:"-"` // trusted desktop candidate repair, not a review verdict
	RequireScope  bool           `json:"-"` // 新版研发交审必须明确填写交付范围。
	DeliveryScope *DeliveryScope `json:"delivery_scope,omitempty"`

	Replies         []ReworkItem    `json:"-"` // MCP 的逐项返工证据。
	DecisionReplies []DecisionReply `json:"-"` // Desktop typed decision completion receipt; nil retains legacy Markdown.
	// Description is an internal, atomic development handoff checklist update.
	Description *string `json:"-"`

	VerificationRepairColumn int64  `json:"-"` // 本机合并后验证失败，直接开启修正迭代
	NoCode                   bool   `json:"-"`
	Acceptance               bool   `json:"-"`
	HumanDigest              string `json:"-"`
	DispatchFeedbackDigest   string `json:"-"` // Desktop-only formal handoff input fence.
	Summary                  string `json:"summary"`
	Branch                   string `json:"branch"`
	URL                      string `json:"url"`
	ColumnID                 int64  `json:"column_id"`
	// BeforeID、AfterID 指定任务在目标列里放到哪项任务的前面或后面，最多填一个。
	BeforeID int64 `json:"before_id"`
	AfterID  int64 `json:"after_id"`
	// Top 保留给旧内部调用方；跨列未指定参照时始终默认置顶。
	Top bool `json:"-"`
	// MergedCommits 和 Version 由 MCP 审查交接提供，REST 仍使用原有交接协议。
	MergedCommits []string `json:"-"`
	Version       *int64   `json:"-"`
}
