package kanban

import (
	"context"
	"strings"
)

// 起步模板只在创建看板时使用一次：列名、指令和默认规则的名称按界面语言生成，
// 升级时只替换指纹完全匹配的旧内置指令，保留用户定制。

// textKind 标识起步模板里用到的是哪一段列文案。
type textKind int

const (
	textIdea textKind = iota
	textTodo
	textDoing
	textReview
	textDone
	textKindCount
)

// defaultLocale 不认识的界面语言一律按它处理。
const defaultLocale = "en"

// columnText 是一列的名称和给 agent 看的指令。
type columnText struct {
	Name, Instruction string
}

// localeTexts 是一种界面语言下，起步模板用到的全部文案。
// 指令里不写下一列叫什么名字，这样用户把列改名以后，指令仍然是对的。
type localeTexts struct {
	Columns [textKindCount]columnText
	// 三条默认自动化规则的名称：开始计时、完成计时、重新打开。
	RuleStart, RuleFinish, RuleReopen string
}

// engineerText 是一位起步工程师的名称和角色提示词。
type engineerText struct {
	Name, Prompt string
}

// 起步工程师在 seedEngineerTexts 里的下标。
const (
	seedDev1 = iota
	seedDev2
	seedReview
	engineerSeedCount
)

// seedEngineerTexts 是起步工程师的名称和角色提示词。名称固定用英文名、提示词固定写中文，
// 不随界面语言变化；之后都是看板自己的数据，可以随意改。
var seedEngineerTexts = [engineerSeedCount]engineerText{
	seedDev1:   {Name: "Atlas", Prompt: seedDevPrompt},
	seedDev2:   {Name: "Orion", Prompt: seedDevPrompt},
	seedReview: {Name: "Sentinel", Prompt: "你是测试工程师，只验收，不改代码。先只读了解任务并向调度者回传审查方案，等方案评论成功后再开始验收。对照任务原文逐条检查，运行测试、构建和静态检查，必要时实际运行功能；回传逐项验收结果和依据，页面验收时回传实际效果截图。给出通过或不通过的结论，不通过时写清哪里不对、怎么复现、怎么改。"},
}

// seedDevPrompt 是两位起步全栈工程师共用的角色提示词。
const seedDevPrompt = "你是全栈工程师，前端、后端、数据库和测试都能做。先只读了解任务和相关代码，向调度者回传研发方案，等方案评论成功后再开工。改动只围绕任务本身，保持项目现有风格；做完自己跑测试和构建，确认通过再交付，总结里写清改了什么、怎么验证的。"

// engineerSeedKinds 是各起步工程师的类型。
var engineerSeedKinds = [engineerSeedCount]string{EngineerDev, EngineerDev, EngineerReview}

// engineerSeeds 是各模板起步招募哪些工程师：研发模板 2 个全栈加 1 个测试，
// 简单模板没有审查列，只有 2 个全栈，empty 没有。
var engineerSeeds = map[string][]int{
	TemplateDev:    {seedDev1, seedDev2, seedReview},
	TemplateSimple: {seedDev1, seedDev2},
}

// columnSpec 描述模板里的一列：用哪段文案、完成标记，以及完成后去哪一列。
type columnSpec struct {
	Text   textKind
	IsDone bool
	Next   int // 下一列在模板里的下标，-1 表示没有
}

// templateColumns 是各模板的列，按从左到右的顺序。empty 没有列。
var templateColumns = map[string][]columnSpec{
	TemplateDev: {
		{Text: textIdea, Next: 1},
		{Text: textTodo, Next: 2},
		{Text: textDoing, Next: 3},
		{Text: textReview, Next: 4},
		{Text: textDone, IsDone: true, Next: -1},
	},
	TemplateSimple: {
		{Text: textTodo, Next: 1},
		{Text: textDoing, Next: 2},
		{Text: textDone, IsDone: true, Next: -1},
	},
	TemplateEmpty: nil,
}

// NormalizeLocale 把各种写法的语言标识归并到支持的四种之一：
// zh-CN、zh-TW、en、ja。大小写和下划线都不敏感，不认识的返回 defaultLocale。
func NormalizeLocale(locale string) string {
	l := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(locale), "_", "-"))
	switch {
	case l == "zh-tw" || l == "zh-hk" || l == "zh-mo" || strings.HasPrefix(l, "zh-hant"):
		return "zh-TW"
	case l == "zh" || strings.HasPrefix(l, "zh-"):
		return "zh-CN"
	case l == "ja" || strings.HasPrefix(l, "ja-"):
		return "ja"
	}
	return defaultLocale
}

// textsFor 返回某种界面语言的模板文案。
func textsFor(locale string) localeTexts {
	return templateTexts[NormalizeLocale(locale)]
}

// templateTexts 是四种界面语言的模板文案。
var templateTexts = map[string]localeTexts{
	"zh-CN": {
		Columns: [textKindCount]columnText{
			textIdea: {
				Name:        "收件箱",
				Instruction: "这一列是人收集想法的地方，agent 不处理这里已有的任务：不派发子 agent，不领取，不动手实现，也不要移动或修改别人创建的任务。你可以在这里创建新任务，并把自己创建的任务移到下一列，之后才轮到研发承接；需要时可以在任务下留言补充分析。",
			},
			textTodo: {
				Name:        "待办",
				Instruction: "有空位先查进行中，再用 next_card 领取待办（只数研发工程师，审查占用的不算）。读领取结果，用 move_card 带 version 和 keep_claim_for_engineer_id 进入进行中。按 Slate Skill 处理权限或证据阻断。",
			},
			textDoing: {
				Name:        "进行中",
				Instruction: "一个终端只跑一个调度 agent。并发按名册算，有几个空闲研发名额就一次领几个研发任务、同时派出各自的子 agent，一个任务新开一个子 agent。审查的名额另算，不占研发名额。工作区隔离必须由你主动做，绝不能让多个任务共用同一个目录。新建前按 Skill 固定主工作区当前分支或显式目标及完整 SHA，git worktree add 使用该 SHA，已有现场直接复用。用 comment_card 发布只读计划，评论成功后再开发、测试和提交。用 update_card 贴已有标签，不要新建标签，补「任务项」清单，再用 finish_card 交审，不自行合并或推送。",
			},
			textReview: {
				Name:        "审查",
				Instruction: "直接领取审查，不要先移到「进行中」。用 comment_card 发布独立只读方案，评论成功后开始验证，不改源码。comment_card 记录实际截图、命令和证据，逐项标明 - [x] 或 - [ ]。证据不足不得通过。技术退回到研发。通过后按 Slate Skill 安全合入原目标分支，finish_card 记录回执并移入交付，人工审核在交付后独立进行。",
			},
			textDone: {
				Name:        "交付",
				Instruction: "这一列是已经完成的任务：agent 一律不要操作，包括领取、移出、修改任务和留言，也不要派发子 agent。只有审查通过时，审查才能把任务移进来；其他情况要移动或修改，都由人来做。",
			},
		},
		RuleStart: "开始计时", RuleFinish: "完成计时", RuleReopen: "重新打开",
	},
	"zh-TW": {
		Columns: [textKindCount]columnText{
			textIdea: {
				Name:        "收件匣",
				Instruction: "這一列是人收集想法的地方，agent 不處理這裡已有的任務：不派發子 agent，不領取，不動手實作，也不要移動或修改別人建立的任務。你可以在這裡建立新任務，並把自己建立的任務移到下一列，之後才輪到研發承接；需要時可以在任務下留言補充分析。",
			},
			textTodo: {
				Name:        "待辦",
				Instruction: "有空位先查進行中，再用 next_card 領取待辦。move_card 帶 version 和 keep_claim_for_engineer_id 進入研發。",
			},
			textDoing: {
				Name:        "進行中",
				Instruction: "依 Slate Skill 隔離工作區，git worktree add 使用主工作區目前分支或明確指定分支的完整 SHA，既有現場直接復用。唯讀方案以 comment_card 留言成功後開始開發、測試和提交。update_card 僅貼既有標籤，不要新建標籤，補「任務項」清單，再用 finish_card 交接審查。",
			},
			textReview: {
				Name:        "審查",
				Instruction: "在審查欄領取，獨立唯讀方案以 comment_card 留言成功後驗證，不改程式碼。comment_card 記錄實際畫面截圖及 - [x] / - [ ] 證據，缺證據不通過。失敗退回研發。通過後依 Slate Skill 合入原目標分支，finish_card 記錄回執並移入交付，再由使用者獨立驗收。",
			},
			textDone: {
				Name:        "交付",
				Instruction: "這一列是已經完成的任務：agent 一律不要操作，包括領取、移出、修改任務與留言，也不要派發子 agent。只有審查通過時，審查才能把任務移進來；其他情況要移動或修改，都由人來做。",
			},
		},
		RuleStart: "開始計時", RuleFinish: "完成計時", RuleReopen: "重新開啟",
	},
	"en": {
		Columns: [textKindCount]columnText{
			textIdea: {
				Name:        "Inbox",
				Instruction: "This column is where people collect ideas. Agents do not work on the tasks already here: do not dispatch sub-agents, do not claim them, do not start implementing, and do not move or edit tasks that others created. You may create new tasks here and move the ones you created to the next column, and only then does development pick them up. You may leave a comment with extra analysis if it helps.",
			},
			textTodo: {
				Name:        "To do",
				Instruction: "With development capacity, check active work then claim via next_card. Move to development with version and keep_claim_for_engineer_id.",
			},
			textDoing: {
				Name:        "In progress",
				Instruction: "Use the Slate Skill to isolate work. Run git worktree add at the full SHA of the explicit target or current project branch. Resume existing work. Post the plan via comment_card. Implement, test and commit only after the comment is saved with the read-only plan. Use update_card for existing tags (do not create new tags) and the list of task items, then finish_card for review.",
			},
			textReview: {
				Name:        "Review",
				Instruction: "Claim in review. Post the plan via comment_card. Verify independently only after the comment is saved with the review plan. Record screenshots of the actual pages, commands and - [x] / - [ ] evidence with comment_card. Return failures to development. On success integrate into the recorded target per Slate Skill, record the receipt via finish_card, and deliver immediately. Human acceptance follows delivery.",
			},
			textDone: {
				Name:        "Delivered",
				Instruction: "This column holds finished tasks. Agents must not touch it: do not claim, move out, edit or comment on tasks here, and do not dispatch sub-agents. Only review may move a task in, and only when the review passes; any other move or edit is done by a person.",
			},
		},
		RuleStart: "Start timer", RuleFinish: "Finish timer", RuleReopen: "Reopen",
	},
	"ja": {
		Columns: [textKindCount]columnText{
			textIdea: {
				Name:        "受信トレイ",
				Instruction: "この列は人がアイデアを集める場所で、エージェントはここにあるタスクを処理しません。サブエージェントを割り当てず、担当せず、実装も始めず、他の人が作ったタスクを移動・編集しないでください。ここで新しいタスクを作り、自分で作ったタスクを次の列へ移せます。開発が引き受けるのはその後です。必要なら、タスクにコメントで分析を補足できます。",
			},
			textTodo: {
				Name:        "未着手",
				Instruction: "開発枠が空いたら進行中を先に確認し、next_card で取得後、version と keep_claim_for_engineer_id を付けて開発へ移動します。",
			},
			textDoing: {
				Name:        "進行中",
				Instruction: "Slate Skill に従い既存の作業を再開します。新規の git worktree add は明示されたブランチまたは現在のブランチの完全な SHA を使用します。計画が comment_card で保存されたことを確認してから実装、テスト、コミットします。update_card で新しいタグは作らず、タスク項目の一覧を追記し finish_card でレビューに渡します。",
			},
			textReview: {
				Name:        "レビュー",
				Instruction: "レビュー列で取得し、計画が comment_card で保存されたことを確認してから独立して検証します。comment_card にスクリーンショットと - [x] / - [ ] の根拠を記載します。不合格なら開発に戻します。合格なら元のブランチに統合し finish_card で記録し納品します。利用者の確認は納品後です。",
			},
			textDone: {
				Name:        "納品",
				Instruction: "この列は完了したタスクです。エージェントは一切操作しないでください。この列のタスクの担当、移動、編集、コメントも、サブエージェントの割り当ても禁止です。タスクを移せるのは、レビューが合格したときのレビューだけで、それ以外の移動や編集は人が行います。",
			},
		},
		RuleStart: "開始時刻を記録", RuleFinish: "完了時刻を記録", RuleReopen: "再オープン",
	},
}

// seedColumns 按模板和语言为新看板创建起步的列，返回的列按从左到右排列。
// 先把所有列建好，再回填各列的下一列，因为建某一列时它的下一列还没有主键。
// 一个模板最多几列，所以逐条写入即可。
func (u *unit) seedColumns(ctx context.Context, boardID int64, template, locale string) ([]*Column, error) {
	specs := templateColumns[template]
	texts := textsFor(locale)
	now := u.now()
	cols := make([]*Column, len(specs))
	for i, s := range specs {
		t := texts.Columns[s.Text]
		cols[i] = &Column{
			BoardID: boardID, Name: t.Name, Instruction: t.Instruction,
			IsDone: s.IsDone,
			Sort:   int64(i+1) * columnSortStep, CreatedAt: now, UpdatedAt: now,
		}
		if err := u.column.Create(ctx, cols[i]); err != nil {
			return nil, wrapDB("创建起步的列", err)
		}
	}
	for i, s := range specs {
		if s.Next < 0 {
			continue
		}
		cols[i].NextColumnID = cols[s.Next].ID
		if err := u.column.Save(ctx, cols[i]); err != nil {
			return nil, wrapDB("回填下一列", err)
		}
	}
	return cols, nil
}

// defaultRules 按列的情况生成起步的自动化规则，名称按界面语言。
// 以模板的进行中列名称识别开始列、"完成列"当作完成，所以只要模板里有这样的列就有对应的规则：
// 进入进行中写开始时间、进入完成写完成时间、离开完成清空完成时间。写时间都只在为空时才写，
// 不会覆盖人手动填的值。empty 模板没有列，也就没有规则。
func defaultRules(texts localeTexts, cols []*Column) []*Rule {
	var doing, done *Column
	for _, c := range cols {
		if c.Name == texts.Columns[textDoing].Name && doing == nil {
			doing = c
		}
		if c.IsDone && done == nil {
			done = c
		}
	}
	var rules []*Rule
	if doing != nil {
		rules = append(rules, &Rule{
			Name: texts.RuleStart, TriggerType: TriggerCardEntered, ColumnID: doing.ID,
			Actions: []RuleAction{{Type: ActionSetStartedAt, Mode: ModeIfEmpty}},
		})
	}
	if done != nil {
		rules = append(rules,
			&Rule{
				Name: texts.RuleFinish, TriggerType: TriggerCardEntered, ColumnID: done.ID,
				Actions: []RuleAction{{Type: ActionSetFinishedAt, Mode: ModeIfEmpty}},
			},
			&Rule{
				Name: texts.RuleReopen, TriggerType: TriggerCardLeft, ColumnID: done.ID,
				Actions: []RuleAction{{Type: ActionClearFinishedAt}},
			})
	}
	return rules
}

// seedRules 为新看板创建起步的自动化规则并返回，顺序就是执行顺序。
// 起步规则是模板自己生成的，不走用户输入的校验，但测试会保证它们都能通过 normalizeRule。
func (u *unit) seedRules(ctx context.Context, boardID int64, locale string, cols []*Column) ([]*Rule, error) {
	rules := defaultRules(textsFor(locale), cols)
	now := u.now()
	for i, r := range rules {
		r.BoardID, r.Enabled, r.Sort = boardID, true, int64(i+1)*ruleSortStep
		r.CreatedAt, r.UpdatedAt = now, now
		if err := u.rule.Create(ctx, r); err != nil {
			return nil, wrapDB("创建起步的规则", err)
		}
	}
	if rules == nil {
		rules = []*Rule{}
	}
	return rules, nil
}
