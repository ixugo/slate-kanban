package mcpapi

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"slate-kanban/internal/core/kanban"
)

// okOut 是"操作完成、没有别的要返回"的工具的输出，例如释放领取和各种删除。
type okOut struct {
	OK bool `json:"ok"`
}

// nextCardOut 是 next_card 的输出。没有可做的任务时 card 是 null，不是错误，此时没有 agent_notice。
type nextCardOut struct {
	leaseInfo
	Card   *taskContext `json:"card"`
	Notice string       `json:"agent_notice,omitempty"`
}

// nextCardIn 是 next_card 的入参。
type nextCardIn struct {
	FreshOnly bool `json:"fresh_only,omitempty" jsonschema:"新派发传 true，跳过包括同名会话在内的所有有效领取"`
	contextCursor
	ColumnID     int64   `json:"column_id,omitempty" jsonschema:"单列编号，与 column_ids 二选一"`
	ColumnIDs    []int64 `json:"column_ids,omitempty" jsonschema:"仅 fresh_only=true 时允许多个同板同角色工作列，共用自动调度的优先级；与 column_id 二选一"`
	BoardID      int64   `json:"board_id" jsonschema:"看板编号，来自 list_boards"`
	LeaseMinutes int     `json:"lease_minutes,omitempty" jsonschema:"领取的租约分钟数，默认 30，最多 1440"`
	EngineerID   int64   `json:"engineer_id,omitempty" jsonschema:"由哪位工程师承担（按列提示词选择研发或测试），来自 get_board 的 engineers；研发绑定允许同 role_id 的空闲成员；不填则优先绑定成员，忙则选择同岗位空闲成员；看板没有工程师时忽略"`
}

// claimCardIn 是 claim_card 的入参。
type claimCardIn struct {
	FreshOnly bool `json:"fresh_only,omitempty" jsonschema:"新派发传 true，跳过包括同名会话在内的所有有效领取，不能与 renew_only 同用"`
	RenewOnly bool `json:"renew_only,omitempty" jsonschema:"仅续有效租约，需原工程师"`
	contextCursor
	CardID       int64 `json:"card_id" jsonschema:"任务编号，是数字 id，不是 SLATE-12 这样的 key"`
	LeaseMinutes int   `json:"lease_minutes,omitempty" jsonschema:"领取的租约分钟数，默认 30，最多 1440"`
	EngineerID   int64 `json:"engineer_id,omitempty" jsonschema:"由哪位工程师承担，来自 get_board 的 engineers，按列提示词选择研发类或测试类型；研发绑定允许同 role_id 的空闲成员；不填则优先绑定成员，忙则选择同岗位空闲成员，无绑定随机挑空闲成员；看板没有工程师时忽略"`
}

// finishCardIn 是 finish_card 的入参。
type finishCardIn struct {
	DeliveryScope *kanban.DeliveryScope `json:"delivery_scope,omitempty"`

	Replies []kanban.ReworkItem `json:"replies,omitempty" jsonschema:"逐项回应本轮阻塞，提供编号、处理结果和新证据，不重复写入正文"`

	Compact       bool     `json:"compact,omitempty"`
	NoCode        bool     `json:"no_code,omitempty" jsonschema:"无分支报告经测试工程师审查后交付"`
	HumanDigest   string   `json:"human_digest,omitempty" jsonschema:"最近一次读取的用户指令摘要，变化时拒绝交接"`
	CardID        int64    `json:"card_id" jsonschema:"任务编号，是数字 id，不是 SLATE-12 这样的 key"`
	MergedCommits []string `json:"merged_commits,omitempty" jsonschema:"仅审查通过的本地任务：已合入主工作区的提交哈希前六位，保持顺序；同时传 version，工具会把列表加进评论"`
	Version       *int64   `json:"version,omitempty" jsonschema:"记录合并结果时必填，使用审查时读到的任务版本"`
	Summary       string   `json:"summary" jsonschema:"研发交接按 Skill 五段格式写实际结果、解决方案（用编程专业术语说明根因、代码路径与实现机制）、测试证据、风险和预览；会作为评论写在任务下；引用同板任务写 #数字（如 #86），引用评论写 评论 ID 加数字（如 评论 ID 801）"`
	Branch        string   `json:"branch,omitempty" jsonschema:"这次工作用的分支名；不填表示不改"`
	URL           string   `json:"url,omitempty" jsonschema:"相关链接，例如合并请求，必须以 http:// 或 https:// 开头；不填表示不改"`
	ColumnID      int64    `json:"column_id,omitempty" jsonschema:"交接到哪一列；不填就去当前列设置的下一列（通常是审查）；按各列 instruction 的约定选择"`
	BeforeID      int64    `json:"before_id,omitempty" jsonschema:"放到目标列这个任务（数字 id）的前面；和 after_id 最多填一个；都不填放到目标列最顶部"`
	AfterID       int64    `json:"after_id,omitempty" jsonschema:"放到目标列这个任务（数字 id）的后面；和 before_id 最多填一个"`
}

const commentCardTool = "comment_card"

// commentCardIn 是 comment_card 的入参。
type commentCardIn struct {
	Decision *kanban.DecisionAction `json:"decision,omitempty"`
	Blockers []kanban.ReworkItem    `json:"blockers,omitempty" jsonschema:"审查持有人逐项列出需要返工的问题，不重复写入正文"`

	Compact bool   `json:"compact,omitempty"`
	CardID  int64  `json:"card_id" jsonschema:"任务编号，是数字 id，不是 SLATE-12 这样的 key"`
	Body    string `json:"body" jsonschema:"评论正文，1 到 20000 字；引用同板任务写 #数字（如 #86），网页上可悬浮和点击；引用评论写 评论 ID 加数字（如 评论 ID 801），跨卡引用写 任务卡 #86 下的评论 ID 801；评论只能新增，不能修改"`
}

// createCardIn 是创建任务的入参，agent 视图只有这些字段。
type createCardIn struct {
	DeliveryScope *kanban.DeliveryScope `json:"delivery_scope,omitempty"`
	EvidenceType  string                `json:"evidence_type,omitempty" jsonschema:"建卡时明确选择 auto、ui、interaction、backend、cli、config、docs、mixed；仅 ui、interaction、mixed 强制运行截图"`

	WaitsOn     []int64  `json:"waits_on,omitempty" jsonschema:"依赖的任务编号（数字 id）；依赖没完成之前这个任务处于等待状态"`
	BoardID     int64    `json:"board_id" jsonschema:"看板编号，来自 list_boards"`
	Title       string   `json:"title" jsonschema:"标题，1 到 200 字，单行"`
	Description string   `json:"description,omitempty" jsonschema:"详细描述，最多 20000 字；建卡前写清实施方案和可执行的验证项"`
	ColumnID    int64    `json:"column_id,omitempty" jsonschema:"放进哪一列；不填放进第一列；新任务放在该列最顶部"`
	Tags        []string `json:"tags,omitempty" jsonschema:"标签文字，最多 10 个，每个 1 到 30 字；看板标签库里没有的文字会新建一个没有颜色的标签，agent 不要这样新建，只贴已有的标签，优先用 tag_ids；和 tag_ids 只填一个"`
	TagIDs      []int64  `json:"tag_ids,omitempty" jsonschema:"标签主键，来自 get_board 的 tags；agent 只能贴这里已有的标签；可以选没有文字的标签；和 tags 只填一个"`
	Branch      string   `json:"branch,omitempty" jsonschema:"关联的分支名"`
	URL         string   `json:"url,omitempty" jsonschema:"关联的链接，必须以 http:// 或 https:// 开头"`
}

// createCardAdminIn 是管理视图的创建任务入参：在 agent 的字段之外还有规划类字段，这些只有人能写。
type createCardAdminIn struct {
	createCardIn
	Priority   int    `json:"priority,omitempty" jsonschema:"优先级：0 未设置，1 低，2 中，3 高"`
	HumanOnly  bool   `json:"human_only,omitempty" jsonschema:"为 true 表示只能由人处理，agent 不会领取"`
	EngineerID int64  `json:"engineer_id,omitempty" jsonschema:"绑定一位研发类工程师（全栈、前端、后端、UI，来自 get_board 的 engineers），领取时由他或同 role_id 的空闲成员承担；不填表示领取时随机分配"`
	DueAt      string `json:"due_at,omitempty" jsonschema:"到期时间，RFC3339 格式，例如 2026-12-01T18:00:00+08:00"`
	StartedAt  string `json:"started_at,omitempty" jsonschema:"开始时间，RFC3339 格式；通常由自动化规则写入"`
	FinishedAt string `json:"finished_at,omitempty" jsonschema:"完成时间，RFC3339 格式；通常由自动化规则写入"`
}

// updateCardIn 是修改任务的入参，agent 视图只有这些字段。指针字段为 null 或不填都表示不改。
type updateCardIn struct {
	Compact      bool      `json:"compact,omitempty"`
	TargetBranch string    `json:"target_branch,omitempty" jsonschema:"任务创建时的本地目标分支，与 branch、base_sha、version 同传"`
	BaseSHA      string    `json:"base_sha,omitempty" jsonschema:"创建任务分支的完整提交 SHA"`
	CardID       int64     `json:"card_id" jsonschema:"任务编号，是数字 id，不是 SLATE-12 这样的 key"`
	Version      *int64    `json:"version,omitempty" jsonschema:"你上次读到的 version；带上后，任务已被别人改过就返回 ErrCardVersionConflict，而不是覆盖对方的修改"`
	Title        *string   `json:"title,omitempty" jsonschema:"新标题；不填不改"`
	Description  *string   `json:"description,omitempty" jsonschema:"新描述，整体替换；不填不改"`
	Tags         *[]string `json:"tags,omitempty" jsonschema:"新标签文字列表，整体替换（没有文字的标签会被去掉，要保留请用 tag_ids）；agent 不要用它新建标签，优先用 tag_ids；传空数组清空；不填不改；和 tag_ids 只填一个"`
	TagIDs       *[]int64  `json:"tag_ids,omitempty" jsonschema:"新标签主键列表，来自 get_board 的 tags，整体替换；agent 只能贴已有的标签；传空数组清空；不填不改；和 tags 只填一个"`
	Branch       *string   `json:"branch,omitempty" jsonschema:"分支名；传空字符串清除；不填不改"`
	URL          *string   `json:"url,omitempty" jsonschema:"链接，必须以 http:// 或 https:// 开头；传空字符串清除；不填不改"`
}

// updateCardAdminIn 是管理视图的修改任务入参：在 agent 的字段之外还有规划类字段。
type updateCardAdminIn struct {
	updateCardIn
	EvidenceType *string  `json:"evidence_type,omitempty" jsonschema:"验收证据类型：auto、ui、interaction、backend、cli、config、docs、mixed；仅 ui、interaction、mixed 强制独立运行截图"`
	Priority     *int     `json:"priority,omitempty" jsonschema:"优先级：0 未设置，1 低，2 中，3 高；不填不改"`
	HumanOnly    *bool    `json:"human_only,omitempty" jsonschema:"是否只能由人处理；不填不改"`
	EngineerID   *int64   `json:"engineer_id,omitempty" jsonschema:"绑定的研发工程师编号，来自 get_board 的 engineers；传 0 取消绑定；不填不改"`
	WaitsOn      *[]int64 `json:"waits_on,omitempty" jsonschema:"依赖的任务编号，整体替换；传空数组清空；不填不改"`
	DueAt        *string  `json:"due_at,omitempty" jsonschema:"到期时间，RFC3339 格式；传空字符串清除；不填不改"`
	StartedAt    *string  `json:"started_at,omitempty" jsonschema:"开始时间，RFC3339 格式；传空字符串清除；不填不改"`
	FinishedAt   *string  `json:"finished_at,omitempty" jsonschema:"完成时间，RFC3339 格式；传空字符串清除；不填不改"`
}

// moveCardIn 是 move_card 的入参。
type moveCardIn struct {
	FailedReview *kanban.FailedReview `json:"failed_review,omitempty" jsonschema:"审查失败时将评论、可合并的失败评论含本轮及上次摘要满3条时滚动压缩和退回原子提交，不再另发失败评论"`
	ReturnReason string               `json:"return_reason,omitempty" jsonschema:"审查退回原因 defect、correction、merge、waiting 或 other"`
	contextCursor
	Compact  bool   `json:"compact,omitempty"`
	Version  *int64 `json:"version,omitempty"`
	Keep     int64  `json:"keep_claim_for_engineer_id,omitempty" jsonschema:"同工程师连续研发移列，需有效租约和版本"`
	CardID   int64  `json:"card_id" jsonschema:"任务编号，是数字 id，不是 SLATE-12 这样的 key"`
	ColumnID int64  `json:"column_id,omitempty" jsonschema:"移到哪一列；不填表示留在当前列，只调整顺序"`
	BeforeID int64  `json:"before_id,omitempty" jsonschema:"放到这个任务（数字 id）的前面；和 after_id 最多填一个"`
	AfterID  int64  `json:"after_id,omitempty" jsonschema:"放到这个任务（数字 id）的后面；和 before_id 最多填一个；都不填放到目标列最顶部"`
}

// setProjectPathIn 是 set_project_path 的入参。
type setProjectPathIn struct {
	BoardID     int64  `json:"board_id" jsonschema:"看板编号，来自 list_boards"`
	ProjectPath string `json:"project_path" jsonschema:"这个看板对应的项目在本机的绝对路径，例如 /Users/me/work/slate"`
}

// input 把 agent 视图的创建入参换成 Core 的入参。规划类字段保持零值，也就是"没有填"。
func (in createCardIn) input() kanban.CreateCardInput {
	return kanban.CreateCardInput{
		DeliveryScope: in.DeliveryScope, EvidenceType: in.EvidenceType, WaitsOn: in.WaitsOn, Title: in.Title, Description: in.Description, ColumnID: in.ColumnID,
		Tags: in.Tags, TagIDs: in.TagIDs, Branch: in.Branch, URL: in.URL,
	}
}

// input 把管理视图的创建入参换成 Core 的入参，带上规划类字段。
func (in createCardAdminIn) input() kanban.CreateCardInput {
	out := in.createCardIn.input()
	out.Priority, out.HumanOnly = in.Priority, in.HumanOnly
	out.DueAt, out.StartedAt, out.FinishedAt = in.DueAt, in.StartedAt, in.FinishedAt
	out.EngineerID = in.EngineerID
	return out
}

// patch 把 agent 视图的修改入参换成 Core 的入参。规划类字段保持 nil，也就是"不修改"。
func (in updateCardIn) patch() kanban.UpdateCardInput {
	return kanban.UpdateCardInput{
		Title: in.Title, Description: in.Description, Tags: in.Tags, TagIDs: in.TagIDs,
		Branch: in.Branch, URL: in.URL, Version: in.Version, TargetBranch: in.TargetBranch, BaseSHA: in.BaseSHA,
	}
}

// patch 把管理视图的修改入参换成 Core 的入参，带上规划类字段。
func (in updateCardAdminIn) patch() kanban.UpdateCardInput {
	out := in.updateCardIn.patch()
	out.EvidenceType = in.EvidenceType
	out.Priority, out.HumanOnly, out.WaitsOn = in.Priority, in.HumanOnly, in.WaitsOn
	out.DueAt, out.StartedAt, out.FinishedAt = in.DueAt, in.StartedAt, in.FinishedAt
	out.EngineerID = in.EngineerID
	return out
}

// registerWorkTools 注册干活用的工具。两个视图都有的几个（释放、交接、评论、移动）先注册；
// 之后 agent 视图加上领取类、创建和修改任务、写项目路径，管理视图加上带规划类字段的创建和修改。
func (a API) registerWorkTools(s *mcp.Server, v view) {
	a.registerAcceptanceMatrix(s, v)
	a.registerSharedWork(s)
	if v == viewAdmin {
		a.registerAdminCards(s)
		return
	}
	a.registerAgentWork(s)
}

// registerSharedWork 注册人和 agent 都有的干活工具。权限上的差别由 Core 判断：
// agent 只能动自己持有的任务，人可以动任何任务。
func (a API) registerSharedWork(s *mcp.Server) {
	register(s, spec{
		name: "release_card", kind: kindWrite,
		desc: "释放领取，卡片仍在原列。人可收回领取，agent 只能释放自己持有的任务。",
	}, a.releaseCard)
	register(s, spec{
		name: "finish_card", kind: kindWrite,
		desc: "审批回执及旧版交接。新版研发用 submit_for_review。实际结果按 1. 2. 逐行编号，一项一句，只写可见变化。方案、证据、风险各写关键信息，不复述结果。仅 evidence_type 为 ui、interaction、mixed 的每轮研发交接须在预览段单独写「运行截图」并另起一行贴新上传的实测图片。auto 与非前端类缺图不阻塞，Figma 不代替运行截图。合入回执不要重复实际结果段。记录合并回执并移入交付列，done 和 pending_acceptance 可同时为真。",
	}, a.finishCard)
	register(s, spec{
		name: commentCardTool, kind: kindWrite,
		desc: "新增任务评论。持有者评论顺延租约。仅 evidence_type 为 ui、interaction、mixed 的审批评论须在预览段单独写「运行截图」并另起一行贴本轮独立运行的新截图，缺图不得合并。",
	}, a.commentCard)
	register(s, spec{
		name: "move_card", kind: kindWrite,
		desc: "移动或重排任务。默认换列释放，连续研发可保留同一有效领取。技术退回用 failed_review 一并提交，含上次摘要和本轮的可合并失败评论满3条即合并。",
	}, a.moveCard)
}

// registerAgentWork 注册只有 agent 视图才有的干活工具。
func (a API) registerAgentWork(s *mcp.Server) {
	a.registerCardReceiptTools(s)
	a.registerReviewGuard(s)
	register(s, spec{name: "submit_for_review", kind: kindWrite, desc: "新版研发交审与返工必用。必须提供 delivery_scope，每项未验内容须有归属。审批后的合并回执用 finish_card。"}, a.submitForReview)
	register(s, spec{name: "start_test_run", kind: kindWrite, desc: "按本轮请求键记录测试开始，传完整提交及脱敏标签，返回服务生成的 id。"}, a.startTestRun)
	register(s, spec{name: "finish_test_run", kind: kindWrite, desc: "按运行 id 记录实际退出码或中断，自动计算耗时。"}, a.finishTestRun)
	register(s, spec{name: "get_test_runs", kind: kindRead, desc: "按卡读取长测检查点、脱敏命令累计耗时、重复率、并行重叠和跨度。记录不能替代原证据。"}, a.getTestRuns)
	register(s, spec{
		name: "next_card", kind: kindWrite,
		desc: "检查前置依赖全部完成。新派发传 fresh_only=true，研发可传同板同角色 column_ids（待办、进行中）；与桌面自动调度共享优先级及审查FIFO。交互续领沿用单列。card 为 null 表示无可领任务。返回详情、评论及列指令。",
	}, a.nextCard)
	register(s, spec{
		name: "claim_card", kind: kindWrite,
		desc: "新派发传 fresh_only=true。领取指定任务或续租，返回详情、评论及列指令。核实依赖均已完成再派发。renew_soon 时立即带原 engineer_id 和 renew_only=true 续租，失败即停。",
	}, a.claimCard)
	register(s, spec{
		name: "create_card", kind: kindWrite,
		desc: "创建任务前按验收选择 evidence_type，检查前置依赖，有则填写 waits_on 数字 ID。column_id 缺省放入第一列。读取设计稿用项目配置的 Figma MCP。卡片只写设计链接、节点和验收要求，不写本机脚本、密钥变量或配置路径。忽略历史卡片中的本机取稿命令。",
	}, a.createCard)
	register(s, spec{
		name: "update_card", kind: kindWrite,
		desc: "更新持有任务中填写的字段。带上 version 避免并发覆盖。",
	}, a.updateCard)
	register(s, spec{
		name: "set_project_path", kind: kindWrite,
		desc: "看板路径为空且人已明确确认后，登记本机绝对路径。已有路径由人修改。",
	}, a.setProjectPath)
}

// registerAdminCards 注册管理视图里带规划类字段的创建和修改任务。
func (a API) registerAdminCards(s *mcp.Server) {
	register(s, spec{
		name: "create_card", kind: kindWrite,
		desc: "创建任务前按验收选择 evidence_type，检查前置依赖，有则填写 waits_on。可以直接设置优先级、仅人处理、依赖、到期时间等规划类字段；column_id 不填放进第一列。",
	}, a.createCardAdmin)
	register(s, spec{
		name: "update_card", kind: kindWrite,
		desc: "修改任务，只更新填写的字段，包括优先级、仅人处理、依赖和三个时间。时间用 RFC3339 格式，传空字符串清除。" +
			"带上 version（上次读到的版本号）可以避免覆盖别人刚做的修改。",
	}, a.updateCardAdmin)
}

// nextCard 为 agent 领取下一个该做的任务，没有时返回 card 为 null。
func (a API) nextCard(ctx context.Context, actor kanban.Actor, in nextCardIn) (any, error) {
	card, err := a.core.NextCard(ctx, actor, in.BoardID, kanban.NextCardInput{FreshOnly: in.FreshOnly, ColumnID: in.ColumnID, ColumnIDs: in.ColumnIDs, LeaseMinutes: in.LeaseMinutes, EngineerID: in.EngineerID})
	if err != nil {
		return nil, err
	}
	if card != nil && (in.Delta || in.Cursor != "") {
		result, err := a.cardResult(actor, in.contextCursor, card)
		return map[string]any{"card": result}, err
	}
	out := nextCardOut{}
	if card != nil {
		task := taskOf(card)
		out.Card = &task
		out.leaseInfo = leaseAt(card.ClaimExpiresAt)
		out.Notice = unclearTaskNotice
	}
	return out, nil
}

// claimCard 领取指定的任务，返回任务全文和「任务不清楚先反馈」的提示。
func (a API) claimCard(ctx context.Context, actor kanban.Actor, in claimCardIn) (any, error) {
	detail, err := a.core.ClaimCard(ctx, actor, in.CardID, kanban.ClaimCardInput{FreshOnly: in.FreshOnly, RenewOnly: in.RenewOnly, LeaseMinutes: in.LeaseMinutes, EngineerID: in.EngineerID})
	if err != nil {
		return nil, err
	}
	return a.cardResult(actor, in.contextCursor, detail)
}

// releaseCard 释放领取。
func (a API) releaseCard(ctx context.Context, actor kanban.Actor, in cardIn) (any, error) {
	_, err := a.core.ReleaseCard(ctx, actor, in.CardID)
	return finished(err)
}

// finishCard 完成交接，返回交接后的任务摘要（带着新的所在列），不回显评论和描述。
func (a API) finishCard(ctx context.Context, actor kanban.Actor, in finishCardIn) (any, error) {
	return a.finishHandoff(ctx, actor, in, false)
}

// submitForReview 区分新版研发交审与旧客户端，防止新版漏填范围。
func (a API) submitForReview(ctx context.Context, actor kanban.Actor, in finishCardIn) (any, error) {
	return a.finishHandoff(ctx, actor, in, true)
}

// finishHandoff 共用交接和回执校验，严格模式仅由服务端按入口指定。
func (a API) finishHandoff(ctx context.Context, actor kanban.Actor, in finishCardIn, requireScope bool) (any, error) {
	input := kanban.FinishCardInput{RequireScope: requireScope, NoCode: in.NoCode, Replies: in.Replies,
		DeliveryScope: in.DeliveryScope, Summary: in.Summary, Branch: in.Branch, URL: in.URL, ColumnID: in.ColumnID,
		BeforeID: in.BeforeID, AfterID: in.AfterID, Top: true,
		HumanDigest: in.HumanDigest, MergedCommits: in.MergedCommits, Version: in.Version,
	}
	if a.local.Verified != nil && (len(in.MergedCommits) > 0 || in.NoCode) {
		note, err := a.local.Verified(ctx, actor, in.CardID, input)
		if err != nil {
			return nil, err
		}
		if note != "" {
			input.Summary += "\n\n" + note
		}
	}
	detail, err := a.core.FinishCard(ctx, actor, in.CardID, input)
	if err != nil {
		return nil, err
	}
	if a.local.AfterFinish != nil {
		a.local.AfterFinish(ctx, detail)
	}
	if in.Compact {
		return writeResult(detail.Card), nil
	}
	return summarize(detail.CardView), nil
}

// commentCard 写一条评论，返回写下的评论。
func (a API) commentCard(ctx context.Context, actor kanban.Actor, in commentCardIn) (any, error) {
	var written *kanban.CommentWriteResult
	var err error
	if in.Decision != nil {
		if in.Blockers != nil {
			return nil, kanban.ErrInvalidInput
		}
		written, err = a.core.Decide(ctx, actor, in.CardID, in.Body, *in.Decision)
	} else {
		written, err = a.core.AddReviewComment(ctx, actor, in.CardID, in.Body, in.Blockers)
	}
	if err != nil {
		return nil, err
	}
	if in.Compact {
		return compactComment(in.CardID, written), nil
	}
	return struct {
		*kanban.Comment
		leaseInfo
		Expires *time.Time `json:"claim_expires_at,omitempty"`
	}{written.Comment, leaseAt(written.LeaseExpires), written.LeaseExpires}, nil
}

// createCard 以 agent 的字段创建任务。
func (a API) createCard(ctx context.Context, actor kanban.Actor, in createCardIn) (any, error) {
	return a.makeCard(ctx, actor, in.BoardID, in.input())
}

// createCardAdmin 以管理视图的字段创建任务，规划类字段也会写入。
func (a API) createCardAdmin(ctx context.Context, actor kanban.Actor, in createCardAdminIn) (any, error) {
	return a.makeCard(ctx, actor, in.BoardID, in.input())
}

// makeCard 创建任务并返回简要字段。两个视图的创建共用它，权限和校验都在 Core；
// 通过 MCP 创建的任务放在所在列的最顶部，最新的在最上面。
func (a API) makeCard(ctx context.Context, actor kanban.Actor, boardID int64, in kanban.CreateCardInput) (any, error) {
	in.Top = true
	card, err := a.core.CreateCard(ctx, actor, boardID, in)
	if err != nil {
		return nil, err
	}
	return a.briefOf(ctx, card)
}

// updateCard 以 agent 的字段修改任务。
func (a API) updateCard(ctx context.Context, actor kanban.Actor, in updateCardIn) (any, error) {
	return a.saveCard(ctx, actor, in.CardID, in.patch(), in.Compact)
}

// updateCardAdmin 以管理视图的字段修改任务，规划类字段也可以改。
func (a API) updateCardAdmin(ctx context.Context, actor kanban.Actor, in updateCardAdminIn) (any, error) {
	return a.saveCard(ctx, actor, in.CardID, in.patch(), in.Compact)
}

// saveCard 修改任务并返回简要字段。两个视图的修改共用它，权限和校验都在 Core。
func (a API) saveCard(ctx context.Context, actor kanban.Actor, cardID int64, patch kanban.UpdateCardInput, compact bool) (any, error) {
	card, err := a.core.UpdateCard(ctx, actor, cardID, patch)
	if err != nil {
		return nil, err
	}
	if compact {
		return writeResult(card), nil
	}
	return a.briefOf(ctx, card)
}

// moveCard 移动任务并返回简要字段。
func (a API) moveCard(ctx context.Context, actor kanban.Actor, in moveCardIn) (any, error) {
	if in.Keep != 0 && in.Version == nil {
		return nil, kanban.ErrInvalidInput
	}
	var proof *kanban.CorrectionProof
	if in.ReturnReason == "correction" && a.local.Correction != nil {
		proof = a.local.Correction(ctx, actor, in.CardID)
	}
	card, err := a.core.MoveCard(ctx, actor, in.CardID, kanban.MoveCardInput{FailedReview: in.FailedReview, ReturnReason: in.ReturnReason, Correction: proof, ExpectedVersion: in.Version, KeepClaimForEngineerID: in.Keep,
		ColumnID: in.ColumnID, BeforeID: in.BeforeID, AfterID: in.AfterID, Top: true,
	})
	if err != nil {
		return nil, err
	}
	if in.Delta || in.Cursor != "" {
		return a.getCard(ctx, actor, readCardIn{cardIn: cardIn{CardID: card.ID}, contextCursor: in.contextCursor})
	}
	if in.Compact {
		return writeResult(card), nil
	}
	return a.briefOf(ctx, card)
}

func writeResult(c *kanban.Card) map[string]any {
	out := map[string]any{"id": c.ID, "key": c.Key, "version": c.Version, "column_id": c.ColumnID, "claimed_by": c.ClaimedBy, "claim_expires_at": c.ClaimExpiresAt, "claim_engineer_id": c.ClaimEngineerID}
	addLease(out, c.ClaimExpiresAt)
	if c.PendingAcceptance {
		out["pending_acceptance"] = true
		out["merged_commits"] = c.MergedCommits
	}
	return out
}

// briefOf 取出写入类工具返回的简要字段，tags 的文字在这里从看板的标签库里查出来。
func (a API) briefOf(ctx context.Context, card *kanban.Card) (any, error) {
	names, err := a.core.CardTagNames(ctx, card)
	if err != nil {
		return nil, err
	}
	return briefOf(card, names), nil
}

// setProjectPath 为 agent 写看板的项目路径。路径不能为空：
// 空路径在人那里表示清除，但 agent 只能写入，所以在这里直接拒绝，免得"写了个空"被当成成功。
func (a API) setProjectPath(ctx context.Context, actor kanban.Actor, in setProjectPathIn) (any, error) {
	path := strings.TrimSpace(in.ProjectPath)
	if path == "" {
		return nil, kanban.ErrInvalidInput.WithMsg("项目路径不能为空")
	}
	return a.updateBoard(ctx, actor, updateBoardIn{BoardID: in.BoardID, ProjectPath: &path})
}

// getTestRuns 与 get_card 共用读取权限，只返回本卡的检查点，不运行历史命令。
func (a API) getTestRuns(ctx context.Context, actor kanban.Actor, in cardIn) (any, error) {
	return a.core.CardTestRuns(ctx, in.CardID)
}

// startTestRun 以当前身份记录开始时间，调用者不能伪造时间和持有者。
func (a API) startTestRun(ctx context.Context, actor kanban.Actor, in kanban.StartTestInput) (any, error) {
	return a.core.StartTestRun(ctx, actor, in)
}

// finishTestRun 以当前身份提交实际退出结果。
func (a API) finishTestRun(ctx context.Context, actor kanban.Actor, in kanban.FinishTestInput) (any, error) {
	return a.core.FinishTestRun(ctx, actor, in)
}

func compactComment(id int64, written *kanban.CommentWriteResult) map[string]any {
	out := map[string]any{"id": written.Comment.ID, "card_id": id, "seq": written.EventSeq}
	addLease(out, written.LeaseExpires)
	return out
}
