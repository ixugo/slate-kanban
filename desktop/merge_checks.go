package desktop

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

// 候选检查仅随本次集成命令传递，不能通过 MCP 参数指定。
type candidateCheckKey struct{}

// Legacy approval recovery may consume only an already published receipt.
type publishedReceiptOnlyKey struct{}

// checkedApply 在发布前验证隔离快照，并在最后一次审批复核时检查策略是否改变。
func (d *dispatchRun) checkedApply(ctx context.Context, project string, card *kanban.CardDetail, in mcpapi.MergeRequest, recheck func() error) ([]byte, error) {
	if len(kanban.DecisionHistory(card.Comments)) > 0 {
		return nil, errors.New("请先落实本卡决定再合入")
	}
	if err := kanban.CheckMergeScreenshots(card, in.Approval); err != nil {
		return nil, err
	}
	policy := d.policy(card.BoardID)
	if policy.configured() && (!policy.valid() || policy.Project != project) {
		return nil, errors.New("验证配置无效或项目目录已变化")
	}
	timeout := integrateTimeout
	if policy.BeforeScript != "" {
		timeout += time.Duration(policy.Timeout) * time.Second
	}
	run, stop := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer stop()
	// 只有脚本执行阶段响应取消，发布过程中仍使用 Git 的原子保护。
	if policy.BeforeScript != "" {
		run = context.WithValue(run, candidateCheckKey{}, func(head string) error {
			if err := recheck(); err != nil {
				return err
			}
			p := policy
			p.Script = p.BeforeScript
			msg, failed, err := d.runCheck(ctx, card, head, p, "pre-merge", fmt.Sprintf("合入前验证 · `%s` · `%s`", head, p.Script))
			if err != nil {
				return err
			}
			if failed {
				return errors.New(msg)
			}
			return nil
		})
	}
	// 排队和验证期间可能更换配置，旧快照不得继续发布。
	check := func() error {
		if d.policy(card.BoardID) != policy {
			return errors.New("验证配置已变化，请重新检查")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return recheck()
	}
	args := []string{"apply", "--base", in.Base, "--reviewed-head", in.Head}
	if recoverOnly, _ := ctx.Value(publishedReceiptOnlyKey{}).(bool); recoverOnly {
		args = append(args, "--recover-only")
	}
	return runIntegrateChecked(run, project, card, in.Approval, check, args...)
}

// localProof 绑定已通过的脚本配置、批准评论和任务版本，防止伪造短哈希直接交付。
type localProof struct {
	version, approval int64
	policy            verificationPolicy
	receipt           integrationReceipt
}

// localChecks 只保存本机通过的回执。进程重启后需用原审批重新取得合并结果。
type localChecks struct {
	dispatchRun
	proofs sync.Map
}

// desktopChecks 从私有桌面配置读取脚本，外部请求不传脚本路径。
func desktopChecks(core kanban.Core, logs *dispatchTranscripts, d *desktopDispatch) *localChecks {
	c := &localChecks{}
	c.core = core
	c.transcripts = logs
	if d != nil {
		c.sessions = filepath.Join(filepath.Dir(d.file), "desktop-dispatch-sessions")
		c.verification = d.verificationForBoard
	}
	return c
}

// verificationForBoard 返回一份当前策略快照，避免持锁执行脚本。
func (d *desktopDispatch) verificationForBoard(id int64) verificationPolicy {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.config.Verification[id]
}

// verified 在 finish_card 前核对回执，防止调用者绕开脚本验证。
func (d *localChecks) verified(ctx context.Context, actor kanban.Actor, id int64, in kanban.FinishCardInput) (string, error) {
	c, err := d.core.GetCardDetail(ctx, id)
	if err != nil {
		return "", err
	}
	p := d.policy(c.BoardID)
	if !p.configured() || c.Branch == "" {
		return "", nil
	}
	if !c.ClaimActive || c.ClaimedBy != actor.Name || !actor.IsAgent() {
		return "", kanban.ErrNotHolder
	}
	board, err := d.core.BoardSnapshot(ctx, c.BoardID)
	if err != nil {
		return "", err
	}
	if board.ProjectPath != p.Project {
		return "", kanban.ErrInvalidInput.WithMsg("项目目录已变化")
	}
	v, ok := d.proofs.Load(id)
	if ok {
		proof := v.(localProof)
		if proof.policy == p && in.Version != nil && *in.Version == proof.version && c.Version == proof.version && len(c.Comments) > 0 && c.Comments[len(c.Comments)-1].ID == proof.approval && slices.Equal(proof.receipt.MergedCommits, in.MergedCommits) {
			// 每次交接消费一份本机回执，提交结果不明时可由原审批恢复。
			d.proofs.Delete(id)
			return proof.receipt.Verification, nil
		}
	}
	return "", kanban.ErrInvalidInput.WithMsg("请先使用当前审批调用 merge_card 并通过本机验证")
}
