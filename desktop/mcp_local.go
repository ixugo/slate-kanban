package desktop

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"regexp"
	"strings"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

// localAgentTools 绑定本机的验证策略与会话共享回执。
func localAgentTools(core kanban.Core, logs *dispatchTranscripts, d *desktopDispatch) mcpapi.LocalTools {
	checks := desktopChecks(core, logs, d)
	return mcpapi.LocalTools{Verified: checks.verified,
		AfterFinish: func(ctx context.Context, card *kanban.CardDetail) { cleanupRecordedCard(ctx, core, card) },
		VerifyReviewReceipt: func(ctx context.Context, actor kanban.Actor, id int64, base, head string, regression []mcpapi.RegressionReceipt) ([]mcpapi.RegressionReceipt, error) {
			c, err := core.GetCardDetail(ctx, id)
			if err != nil {
				return nil, err
			}
			if !actor.IsAgent() || !c.ClaimActive || c.ClaimedBy != actor.Name {
				return nil, kanban.ErrNotHolder
			}
			b, err := core.GetBoard(ctx, c.BoardID)
			if err != nil {
				return nil, err
			}
			if err := checkIntegrationTarget(ctx, b.ProjectPath, c); err != nil {
				return nil, kanban.ErrInvalidInput.WithMsg(err.Error())
			}
			actual, err := gitOutput(ctx, b.ProjectPath, "rev-parse", "--verify", "refs/heads/"+c.Branch+"^{commit}")
			if err != nil || actual != head {
				return nil, kanban.ErrInvalidInput.WithMsg("审查提交已变化")
			}
			actualBase, merge, err := reviewedMergeBase(ctx, b.ProjectPath, c.Key, c.Branch, head, c.TargetBranch)
			if err != nil || !merge || actualBase != base {
				return nil, kanban.ErrInvalidInput.WithMsg("审查范围已变化")
			}
			resolved, err := resolveRegressionEntries(ctx, b.ProjectPath, actualBase, head, regression)
			if err != nil {
				return nil, kanban.ErrInvalidInput.WithMsg("receipt_format: " + err.Error())
			}
			return resolved, nil
		},
		// 只在本机读取提交，无法核对时退回普通复审。
		Correction: func(ctx context.Context, actor kanban.Actor, id int64) *kanban.CorrectionProof {
			c, err := core.GetCardDetail(ctx, id)
			if err != nil || !c.ClaimActive || !actor.IsAgent() || c.ClaimedBy != actor.Name || len(c.Comments) == 0 {
				return nil
			}
			b, err := core.GetBoard(ctx, c.BoardID)
			if err != nil {
				return nil
			}
			return correctionEvidence(ctx, b.ProjectPath, c, c.Comments[len(c.Comments)-1].ID)
		},
		// 仅允许有效持有者读取登记仓库，客户端不能指定磁盘路径。
		Preflight: func(ctx context.Context, actor kanban.Actor, id int64) (any, error) {
			c, err := core.GetCardDetail(ctx, id)
			if err != nil {
				return nil, err
			}
			if !actor.IsAgent() || !c.ClaimActive || c.ClaimedBy != actor.Name {
				return nil, kanban.ErrNotHolder
			}
			b, err := core.GetBoard(ctx, c.BoardID)
			if err != nil {
				return nil, err
			}
			report, err := preflightCard(ctx, b.ProjectPath, c)
			if err == nil {
				report.CorrectionEvidence = correctionReview(ctx, core, b.ProjectPath, c, report)
			}
			return report, err
		},
		Terminal: func(ctx context.Context, actor kanban.Actor, id int64) (any, error) {
			c, err := core.GetCardDetail(ctx, id)
			if err != nil {
				return nil, err
			}
			if !actor.IsAgent() || !c.ClaimActive || c.ClaimedBy != actor.Name {
				return nil, kanban.ErrNotHolder
			}
			view := logs.view(dispatchTranscriptKey{c.BoardID, id}, 0)
			if len(view.Runs) == 0 || view.Runs[0].State != "running" {
				return nil, kanban.ErrInvalidInput.WithMsg("当前没有运行中的终端")
			}
			return map[string]any{"run": view.Runs[0], "text": view.Text}, nil
		},
		Merge: func(ctx context.Context, actor kanban.Actor, in mcpapi.MergeRequest) (any, error) {
			return checks.mergeLocalCard(ctx, core, actor, in)
		},
	}
}

var fullGitID = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")

// mergeLocalCard 仅在本机策略通过后返回交付回执。
func (d *localChecks) mergeLocalCard(ctx context.Context, core kanban.Core, actor kanban.Actor, in mcpapi.MergeRequest) (any, error) {
	if !fullGitID.MatchString(in.Base) || !fullGitID.MatchString(in.Head) || in.Approval <= 0 {
		return nil, kanban.ErrInvalidInput
	}
	var project, proof string
	var card *kanban.CardDetail
	check := func(ctx context.Context) error {
		c, err := core.GetCardDetail(ctx, in.CardID)
		if err != nil {
			return err
		}
		if !actor.IsAgent() || !c.ClaimActive || c.ClaimedBy != actor.Name {
			return kanban.ErrNotHolder
		}
		b, err := core.GetBoard(ctx, c.BoardID)
		if err != nil {
			return err
		}
		flow, err := templateFlow(b.Columns)
		if err != nil || !(dispatchJob{review: true, flow: flow}).matches(c) || c.Version != in.Version || !filepath.IsAbs(b.ProjectPath) || len(c.Comments) == 0 {
			return kanban.ErrInvalidInput.WithMsg("核对审查列、依赖、版本、项目路径及审批")
		}
		if len(b.Engineers) > 0 {
			reviewer := false
			for _, e := range b.Engineers {
				if e.ID == c.ClaimEngineerID && e.Kind == kanban.EngineerReview {
					reviewer = true
				}
			}
			if !reviewer {
				return kanban.ErrNotHolder
			}
		}
		last := c.Comments[len(c.Comments)-1]
		if last.ID != in.Approval || last.AuthorKind != string(kanban.ActorAgent) || last.Author != actor.Name || !strings.Contains("\n"+last.Body+"\n", "\n"+approvalLine(in.Base, in.Head)+"\n") {
			return kanban.ErrInvalidInput.WithMsg("请用当前审查账号提交最新 Slate review 审批行")
		}
		digest := approvalProof(c, in.Base, in.Head)
		if card != nil && (digest != proof || project != b.ProjectPath || c.ClaimEngineerID != card.ClaimEngineerID) {
			return kanban.ErrInvalidInput.WithMsg("审批上下文已变更")
		}
		card, project, proof = c, b.ProjectPath, digest
		return nil
	}
	if err := check(ctx); err != nil {
		return nil, err
	}
	p := d.policy(card.BoardID)
	d.proofs.Delete(card.ID)
	out, err := d.checkedApply(ctx, project, card, in, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return check(ctx)
	})
	if err != nil {
		return nil, kanban.ErrInvalidInput.WithMsg(err.Error())
	}
	var receipt integrationReceipt
	if err := json.Unmarshal(out, &receipt); err != nil {
		return nil, err
	}
	if p.configured() {
		if err := check(ctx); err != nil {
			return nil, err
		}
		if d.policy(card.BoardID) != p {
			return nil, kanban.ErrInvalidInput.WithMsg("验证配置已改变")
		}
		msg, failed, err := d.postCheck(ctx, project, card, receipt, in.Head, p)
		if err != nil {
			return nil, kanban.ErrInvalidInput.WithMsg("已合入但未交付，修复后用原审批重试：" + err.Error())
		}
		if failed {
			return nil, kanban.ErrInvalidInput.WithMsg(msg + " 已合入但未交付，请保留原审批。")
		}
		if err := check(ctx); err != nil {
			return nil, err
		}
		receipt.Verification = msg
		d.proofs.Store(card.ID, localProof{in.Version, in.Approval, p, receipt})
	}
	return receipt, nil
}
