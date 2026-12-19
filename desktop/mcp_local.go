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

func localAgentTools(core kanban.Core, logs *dispatchTranscripts) mcpapi.LocalTools {
	return mcpapi.LocalTools{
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
			return preflightCard(ctx, b.ProjectPath, c)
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
			return mergeLocalCard(ctx, core, actor, in)
		},
	}
}

var fullGitID = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")

func mergeLocalCard(ctx context.Context, core kanban.Core, actor kanban.Actor, in mcpapi.MergeRequest) (any, error) {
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
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), integrateTimeout)
	defer cancel()
	out, err := runIntegrateChecked(run, project, card, in.Approval, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return check(run)
	}, "apply", "--base", in.Base, "--reviewed-head", in.Head)
	if err != nil {
		return nil, kanban.ErrInvalidInput.WithMsg(err.Error())
	}
	var receipt integrationReceipt
	if err := json.Unmarshal(out, &receipt); err != nil {
		return nil, err
	}
	return receipt, nil
}
