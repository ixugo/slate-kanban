package kanban

import (
	"context"
	"fmt"
	"strconv"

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
	Acceptance  *AcceptanceRunScope `json:"acceptance,omitempty" jsonschema:"本次运行需验证的验收项、断言与完整条件"`
	Desktop     bool                `json:"-"`
	CardID      int64               `json:"card_id"`
	RequestID   string              `json:"request_id" jsonschema:"同一次运行请求重试时保持不变，主动重跑更换标识"`
	Revision    string              `json:"revision" jsonschema:"实际测试的完整提交编号"`
	Command     string              `json:"command" jsonschema:"脱敏命令标签，不传原始命令"`
	Environment string              `json:"environment"`
	Scope       string              `json:"scope"`
	Rerun       bool                `json:"rerun,omitempty"`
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
		request := ""
		if key.request != "" {
			request = fmt.Sprintf("%t/%d/%d/%s/%s", key.desktop, card.Iteration, card.ClaimEngineerID, actor.Name, key.request)
			request = fmt.Sprintf("%d/%s", card.Version, request)
		}
		old, err := u.timedTest.Find(ctx, id, request, key.run)
		if err != nil {
			return wrapDB("读取测试运行", err)
		}
		row, err := fn(u, card, old)
		if err != nil {
			return err
		}
		out = row.Run
		if row.Session != c.clockSession && out.State == "running" {
			out.State = "unknown"
		}
		if row == old {
			return nil
		}
		if request != "" {
			row.Request = request
		}
		if err = u.timedTest.Save(ctx, &row); err != nil {
			return wrapDB("保存测试运行", err)
		}
		return nil
	})
	return out, err
}

// StartTestRun 按请求键复用首次生成的编号与时间。提交、参数或目的变化时必须更换请求键。
func (c Core) StartTestRun(ctx context.Context, actor Actor, in StartTestInput) (TestRun, error) {
	if !fullCommit.MatchString(in.Revision) || !testToken.MatchString(in.Command) || !testToken.MatchString(in.Environment) || !testToken.MatchString(in.Scope) || !testToken.MatchString(in.RequestID) {
		return TestRun{}, invalidf("请提供完整提交和 1 到 48 位脱敏标识，仅限字母数字开头及点、下划线、短横线")
	}
	var fingerprint string
	if in.Acceptance != nil {
		var err error
		fingerprint, err = in.Acceptance.fingerprint()
		if err != nil {
			return TestRun{}, err
		}
		if in.Acceptance.Target.Revision != in.Revision || in.Acceptance.Target.Environment != in.Environment {
			return TestRun{}, invalidf("运行与验收条件的版本和环境必须一致")
		}
	}
	// 首次调用时生成编号，重试时只读取并核对同一运行。
	return c.withClock(ctx, actor, clockKey{card: in.CardID, request: in.RequestID, desktop: in.Desktop}, func(u *unit, card *Card, row TimedTest) (TimedTest, error) {
		role := ""
		if fingerprint != "" {
			var err error
			role, err = acceptanceRole(ctx, u, card)
			if err != nil {
				return TimedTest{}, err
			}
		}
		r := TestRun{AcceptanceClaimVersion: card.Version, AcceptanceRole: role, AcceptanceFingerprint: fingerprint, Desktop: in.Desktop, CardID: card.ID, EngineerID: card.ClaimEngineerID, Agent: actor.Name, Iteration: card.Iteration, Command: in.Command, Scope: in.Scope, Environment: in.Environment, Revision: in.Revision, Intent: "normal"}
		if in.Rerun {
			r.Intent = "rerun"
		}
		if row.ID != "" {
			if row.Run.sameTest() != r.sameTest() || row.Run.Intent != r.Intent || row.Run.AcceptanceFingerprint != r.AcceptanceFingerprint || row.Run.AcceptanceRole != r.AcceptanceRole {
				return TimedTest{}, invalidf("请求编号已用于其他测试")
			}
			return row, nil
		}
		now := c.now()
		r.ID = uuid.NewString()
		r.Evidence = r.ID
		r.Start = now.Unix()
		r.StartMS = now.UnixMilli()
		r.State = "running"
		r.Exit = "-"
		return TimedTest{Session: c.clockSession, ID: r.ID, BoardID: card.BoardID, CardID: card.ID, Run: r}, nil
	})
}

// FinishTestRun 保留首次终态与原始耗时，禁止跨工程师和跨修正轮次完成其他运行。
func (c Core) FinishTestRun(ctx context.Context, actor Actor, in FinishTestInput) (TestRun, error) {
	if len(in.RunID) != 36 || uuid.Validate(in.RunID) != nil || in.Interrupted == (in.ExitCode != nil) {
		return TestRun{}, invalidf("需要有效运行编号，并指定退出码或中断")
	}
	state, exit := "interrupted", "-"
	if in.ExitCode != nil {
		if *in.ExitCode < 0 || *in.ExitCode > 255 {
			return TestRun{}, invalidf("退出码范围是 0 到 255")
		}
		state, exit = "failed", strconv.Itoa(*in.ExitCode)
		if *in.ExitCode == 0 {
			state = "passed"
		}
	}
	// 核对发起人和首次终态，不得用迟到回执覆盖已确认结果。
	return c.withClock(ctx, actor, clockKey{card: in.CardID, run: in.RunID}, func(_ *unit, card *Card, row TimedTest) (TimedTest, error) {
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
			now := c.now()
			r.End = max(r.Start, now.Unix())
			r.DurationMS = max(0, now.UnixMilli()-r.StartMS)
			r.State, r.Exit = state, exit
			return row, nil
		}
		return TimedTest{}, invalidf("本卡没有该测试运行")
	})
}
