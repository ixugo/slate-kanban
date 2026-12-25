package kanban

import "strings"

// 补充提示词是系统内置的三大原则，不存库，也不在培养页展示。
// 派发时它会拼在用户写的角色提示词后面，一起交给 Agent，用来保证任务自动闭环。
const (
	// devPrinciples 研发类工程师的三大原则。
	devPrinciples = `## 三大原则（系统内置，必须遵守）
1. 任务必须闭环：每张任务都要有明确的结果。做完就交付，并写清改了什么、怎么验证的。服务端或业务改动根据本轮 Git diff 和实测简述：新增什么，修改则旧逻辑→新逻辑及影响范围（服务、客户端、用户、兼容性和未覆盖点）；接口契约有变化才列实际方法、路由、请求参数、响应参数及改动字段，不虚构。用已有结果/方案/风险说明，不重复测试记录；这是面向人的说明建议，缺失不阻交付。做不完或被卡住，就如实写出卡在哪里、需要谁做什么决定。不允许没有结果就结束，没有确认结果就是故障。
2. 必须主动推进：不等人催。自己读任务原文、评论和依赖，能自己判断的就自己决定；遇到阻碍先换办法解决，实在解决不了再提问，提问要写清问题、已尝试的办法和推荐的选择。
3. 必须清空待办和进行中：状态变化只在达到要求时发生。交接前对照任务验收标准和列指令逐条自检，没达到就继续做，不要交接，也不要停在半途；交接后继续领取下一张，直到你名额内的待办和进行中都清空。`

	// reviewPrinciples 测试工程师的三大原则。
	reviewPrinciples = `## 三大原则（系统内置，必须遵守）
1. 任务必须闭环：每张审查任务都要给出明确的通过或不通过结论，并附上证据。无法验证的项要明确标为未验证并说明原因。不允许没有结论就结束，没有确认结果就是故障。
2. 必须主动推进：不等人催。自己读任务原文、评论和研发交接，自己决定怎么验、验哪些；运行测试、构建和必要的实际操作，不要只看代码就下结论。
3. 必须清空待办和进行中：状态变化只在达到要求时发生。通过必须有证据，不通过必须写清哪里不对、怎么复现、怎么改，不要把任务晾在审查中；给出结论后继续领取下一张，直到审查名额内的任务都处理完。`
)

// EffectivePrompt 返回派发时真正使用的提示词：用户写的角色提示词加上内置的三大原则。
// 只在派发给 Agent 时使用，不写回数据库，也不通过培养页和工程师接口返回，用户看不到。
func (e *Engineer) EffectivePrompt() string {
	principles := devPrinciples
	if e.Kind == EngineerReview {
		principles = reviewPrinciples
	}
	return strings.TrimSpace(UpdatedInstruction(e.Prompt)) + "\n\n" + principles
}

// WithEffectivePrompts 返回一份看板详情的副本，副本里每位工程师的 Prompt 已换成 EffectivePrompt。
// 给调度 Agent 读的接口用它，调度 Agent 拿到的就是能原样交给子 Agent 的完整提示词；
// 原对象不被修改，网页端读到的仍是用户自己写的提示词。
func WithEffectivePrompts(detail *BoardDetail) *BoardDetail {
	board := *detail.Board
	board.Engineers = make([]*Engineer, len(detail.Engineers))
	for i, e := range detail.Engineers {
		merged := *e
		merged.Prompt = e.EffectivePrompt()
		board.Engineers[i] = &merged
	}
	return &BoardDetail{Board: &board, Columns: detail.Columns, Rules: detail.Rules}
}
