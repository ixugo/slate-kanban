package kanban

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/ixugo/goddd/pkg/orm"
)

// TimedTest 单独保存计时记录，避免新增评论使审批失效。请求键仅在本轮同一持有者内复用。
type TimedTest struct {
	Session string  `gorm:"not null;size:36"`
	ID      string  `gorm:"primaryKey;size:36"`
	BoardID int64   `gorm:"not null;index"`
	CardID  int64   `gorm:"not null;uniqueIndex:idx_timed_card_req"`
	Request string  `gorm:"not null;size:256;uniqueIndex:idx_timed_card_req"`
	Run     TestRun `gorm:"serializer:json;type:text;not null"`
}

// TimedTestStorer 只处理计时记录的存取，状态迁移由领域层判断。
type TimedTestStorer interface {
	WithTx(orm.Tx) TimedTestStorer
	Find(context.Context, int64, string, string) (TimedTest, error)
	ListByCard(context.Context, int64) ([]TimedTest, error)
	Save(context.Context, *TimedTest) error
	DeleteByCard(context.Context, int64) error
	DeleteByBoard(context.Context, int64) error
}

// StartTestInput 只接收脱敏标签，禁止传入原始命令和文件路径。
type StartTestInput struct {
	BaselineComparison   bool                  `json:"baseline_comparison,omitempty" jsonschema:"Only independent review of the actual fixed card base SHA in a separate clean checkout; reviewer-reported."`
	Acceptance           *AcceptanceRunScope   `json:"acceptance,omitempty" jsonschema:"本次运行需验证的验收项、断言与完整条件"`
	RetryOfRunID         string                `json:"-"`
	AdditionalAcceptance []AcceptanceCriterion `json:"-"` // 同一次真实 suite 的其他断言，继承主验收条件。
	Desktop              bool                  `json:"-"`
	CardID               int64                 `json:"card_id"`
	RequestID            string                `json:"request_id" jsonschema:"同一次运行请求重试时保持不变，主动重跑更换标识"`
	Revision             string                `json:"revision" jsonschema:"实际测试的完整提交编号"`
	Command              string                `json:"command" jsonschema:"脱敏命令标签，不传原始命令"`
	Environment          string                `json:"environment"`
	Scope                string                `json:"scope"`
	Rerun                bool                  `json:"rerun,omitempty"`
}

// FinishTestInput 要求退出码与中断二选一，缺失信息不能推断通过。
type FinishTestInput struct {
	Desktop     bool   `json:"-"`
	CardID      int64  `json:"card_id"`
	RunID       string `json:"run_id"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	Interrupted bool   `json:"interrupted,omitempty"`
}

// clockKey 开始时按请求键定位，结束时按运行编号定位。
type clockKey struct {
	card         int64
	request, run string
	desktop      bool
}

// withClock 在看板锁内验证领取和更新记录。通过任务和请求键或运行编号直接定位。
func (c Core) withClock(ctx context.Context, actor Actor, key clockKey, fn func(*unit, *Card, TimedTest) (TimedTest, error)) (TestRun, error) {
	if err := requireAgent(actor); err != nil {
		return TestRun{}, err
	}
	id := key.card
	if id <= 0 {
		return TestRun{}, invalidf("任务编号必须为正数")
	}
	board, err := c.boardOfCard(ctx, id)
	if err != nil {
		return TestRun{}, err
	}
	var out TestRun
	// 领取校验和实际计时写入共享看板锁，防止并发重试生成两次运行。
	err = c.run(ctx, board, func(u *unit) error {
		card, err := u.loadCard(ctx, board, id)
		if err != nil {
			return err
		}
		if err = u.checkCardWritable(actor, card); err != nil {
			return err
		}
		if err = u.checkAcceptanceFence(ctx, actor, card); err != nil {
			return err
		}
		out, err = u.withClock(ctx, actor, card, key, fn)
		return err
	})
	return out, err
}

func (u *unit) withClock(ctx context.Context, actor Actor, card *Card, key clockKey, fn func(*unit, *Card, TimedTest) (TimedTest, error)) (TestRun, error) {
	request := ""
	if key.request != "" {
		request = fmt.Sprintf("%t/%d/%d/%s/%s", key.desktop, card.Iteration, card.ClaimEngineerID, actor.Name, key.request)
		request = fmt.Sprintf("%d/%s", card.Version, request)
	}
	old, err := u.timedTest.Find(ctx, card.ID, request, key.run)
	if err != nil {
		return TestRun{}, wrapDB("读取测试运行", err)
	}
	row, err := fn(u, card, old)
	if err != nil {
		return TestRun{}, err
	}
	out := row.Run
	if row.Session != u.core.clockSession && out.State == "running" {
		out.State = "unknown"
	}
	if row == old {
		return out, nil
	}
	if request != "" {
		row.Request = request
	}
	if err = u.timedTest.Save(ctx, &row); err != nil {
		return TestRun{}, wrapDB("保存测试运行", err)
	}
	return out, nil
}

// StartTestRun 按请求键复用首次生成的编号与时间。提交、参数或目的变化时必须更换请求键。
func (c Core) StartTestRun(ctx context.Context, actor Actor, in StartTestInput) (TestRun, error) {
	fp, err := validateStartTestInput(in)
	if err != nil {
		return TestRun{}, err
	}
	return c.withClock(ctx, actor, clockKey{card: in.CardID, request: in.RequestID, desktop: in.Desktop}, startClock(ctx, actor, in, fp))
}
func validateStartTestInput(in StartTestInput) (string, error) {
	if !fullCommit.MatchString(in.Revision) || !testToken.MatchString(in.Command) || !testToken.MatchString(in.Environment) || !testToken.MatchString(in.Scope) || !testToken.MatchString(in.RequestID) {
		return "", invalidf("请提供完整提交和 1 到 48 位脱敏标识，仅限字母数字开头及点、下划线、短横线")
	}
	if in.Acceptance == nil {
		if len(in.AdditionalAcceptance) != 0 {
			return "", invalidf("同一次测试的附加断言需要主验收条件")
		}
		return "", nil
	}
	if in.Acceptance.Target.Revision != in.Revision || in.Acceptance.Target.Environment != in.Environment {
		return "", invalidf("运行与验收条件的版本和环境必须一致")
	}
	scopes := acceptanceScopes(in)
	if len(scopes) > maxAcceptanceCriteria {
		return "", invalidf("同一次实际测试最多验证 %d 个断言", maxAcceptanceCriteria)
	}
	fingerprints := make([]string, 0, len(scopes))
	seen := map[string]bool{}
	for _, scope := range scopes {
		if seen[scope.CriterionID] {
			return "", invalidf("同一次测试中的验收编号不能重复")
		}
		seen[scope.CriterionID] = true
		fp, err := scope.fingerprint()
		if err != nil {
			return "", err
		}
		fingerprints = append(fingerprints, fp)
	}
	slices.Sort(fingerprints)
	return strings.Join(fingerprints, ","), nil
}

// All assertions in a real suite share its exact revision, environment,
// binary and parameters; the model cannot assign independent machine times.
func acceptanceScopes(in StartTestInput) []AcceptanceRunScope {
	if in.Acceptance == nil {
		return nil
	}
	out := []AcceptanceRunScope{*in.Acceptance}
	for _, criterion := range in.AdditionalAcceptance {
		out = append(out, AcceptanceRunScope{CriterionID: criterion.ID, Assertion: criterion.Assertion, Target: in.Acceptance.Target})
	}
	return out
}

func startClock(ctx context.Context, actor Actor, in StartTestInput, fingerprint string) func(*unit, *Card, TimedTest) (TimedTest, error) {
	return func(u *unit, card *Card, row TimedTest) (TimedTest, error) {
		role := ""
		if in.BaselineComparison {
			if in.Acceptance == nil || card.BaseSHA == "" || in.Revision != card.BaseSHA || in.Acceptance.Target.WorktreeDirty || !claimActive(card, u.now()) || card.ClaimedBy != actor.Name {
				return TimedTest{}, invalidf("基线对照只允许当前独立审查在固定干净基线提交上执行")
			}
			if r, err := acceptanceRole(ctx, u, card); err != nil || r != EngineerReview {
				return TimedTest{}, invalidf("基线对照仅允许独立审查")
			}
		}
		if fingerprint != "" {
			// Compatibility: the old single-run tool also prepares its explicit
			// missing assertion before minting the real run, in this transaction.
			for _, scope := range acceptanceScopes(in) {
				criterion := AcceptanceCriterion{ID: scope.CriterionID, Assertion: scope.Assertion}
				if err := u.putAcceptanceCriterion(ctx, actor, card, criterion); err != nil {
					return TimedTest{}, err
				}
			}
			var err error
			role, err = acceptanceRole(ctx, u, card)
			if err != nil {
				return TimedTest{}, err
			}
		}
		r := TestRun{RetryOfRunID: in.RetryOfRunID, BaselineComparison: in.BaselineComparison, AcceptanceClaimVersion: card.Version, AcceptanceRole: role, AcceptanceFingerprint: fingerprint, Desktop: in.Desktop, CardID: card.ID, EngineerID: card.ClaimEngineerID, Agent: actor.Name, Iteration: card.Iteration, Command: in.Command, Scope: in.Scope, Environment: in.Environment, Revision: in.Revision, Intent: "normal"}
		if in.Rerun {
			r.Intent = "rerun"
		}
		if row.ID != "" {
			if row.ID == in.RetryOfRunID {
				return TimedTest{}, invalidf("重新执行必须使用新 request_id，不能复用原失败运行 UUID")
			}
			if row.Run.RetryOfRunID != r.RetryOfRunID || row.Run.sameTest() != r.sameTest() || row.Run.Intent != r.Intent || row.Run.AcceptanceFingerprint != r.AcceptanceFingerprint || row.Run.AcceptanceRole != r.AcceptanceRole || row.Run.BaselineComparison != r.BaselineComparison {
				return TimedTest{}, invalidf("请求编号已用于其他测试")
			}
			return row, nil
		}
		now := u.now()
		r.ID = uuid.NewString()
		r.Evidence = r.ID
		r.Start = now.Unix()
		r.StartMS = now.UnixMilli()
		r.State = "running"
		r.Exit = "-"
		return TimedTest{Session: u.core.clockSession, ID: r.ID, BoardID: card.BoardID, CardID: card.ID, Run: r}, nil
	}
}

// FinishTestRun 保留首次终态与原始耗时，禁止跨工程师和跨修正轮次完成其他运行。
func (c Core) FinishTestRun(ctx context.Context, actor Actor, in FinishTestInput) (TestRun, error) {
	state, exit, err := validateFinishTestInput(in)
	if err != nil {
		return TestRun{}, err
	}
	return c.withClock(ctx, actor, clockKey{card: in.CardID, run: in.RunID}, finishClock(actor, in, state, exit))
}
func validateFinishTestInput(in FinishTestInput) (string, string, error) {
	if len(in.RunID) != 36 || uuid.Validate(in.RunID) != nil || in.Interrupted == (in.ExitCode != nil) {
		return "", "", invalidf("需要有效运行编号，并指定退出码或中断")
	}
	state, exit := "interrupted", "-"
	if in.ExitCode != nil {
		if *in.ExitCode < 0 || *in.ExitCode > 255 {
			return "", "", invalidf("退出码范围是 0 到 255")
		}
		state, exit = "failed", strconv.Itoa(*in.ExitCode)
		if *in.ExitCode == 0 {
			state = "passed"
		}
	}
	return state, exit, nil
}
func finishClock(actor Actor, in FinishTestInput, state, exit string) func(*unit, *Card, TimedTest) (TimedTest, error) {
	return func(u *unit, card *Card, row TimedTest) (TimedTest, error) {
		if row.ID != "" {
			r := &row.Run
			if r.Desktop != in.Desktop || r.Agent != actor.Name || r.EngineerID != card.ClaimEngineerID || r.Iteration != card.Iteration || r.AcceptanceClaimVersion != card.Version {
				return TimedTest{}, ErrNotHolder
			}
			if r.State != "running" {
				if r.State != state || r.Exit != exit {
					return TimedTest{}, invalidf("测试已结束，不能修改结果")
				}
				return row, nil
			}
			now := u.now()
			r.End = max(r.Start, now.Unix())
			r.DurationMS = max(0, now.UnixMilli()-r.StartMS)
			r.State, r.Exit = state, exit
			return row, nil
		}
		return TimedTest{}, invalidf("本卡没有该测试运行")
	}
}
