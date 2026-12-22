package desktop

import (
	"context"
	"os/exec"
	"slate-kanban/internal/core/kanban"
	"strings"
)

// correctionEvidence 只在退回时绑定实际检出的原审提交、主线和审核评论。研发不能传入凭证。
func correctionEvidence(ctx context.Context, project string, c *kanban.CardDetail, evidence int64) *kanban.CorrectionProof {
	p, err := preflightCard(ctx, project, c)
	// Atomic review returns bind the new comment ID in the move transaction.
	if err != nil || evidence < 0 {
		return nil
	}
	return &kanban.CorrectionProof{Head: p.Head, Target: p.Target, Proof: approvalProof(c, p.Target, p.Head), Evidence: evidence}
}

// correctionReview 核实紧邻退回轮次、需求、证据和真实差异。仅给复审建议，不签署审批。
func correctionReview(ctx context.Context, core dispatchCore, project string, c *kanban.CardDetail, p preflightReport) int64 {
	old, err := core.LastCorrection(ctx, c)
	if err != nil || old == nil || old.Target != p.Target || !matchesCorrection(c, old) || !fullGitID.MatchString(old.Head) {
		return 0
	}
	for _, comment := range c.Comments {
		if comment.ID == old.Evidence && comment.Body != "" && comment.AuthorKind == string(kanban.ActorAgent) && correctionDiff(ctx, project, old.Head, p.Head) {
			return old.Evidence
		}
	}
	return 0
}

// matchesCorrection 只允许桌面交接追加一组已完成任务项，不忽略既有描述中的任何变更。
func matchesCorrection(c *kanban.CardDetail, old *kanban.CorrectionProof) bool {
	if approvalProof(c, old.Target, old.Head) == old.Proof {
		return true
	}
	for _, text := range desktopTexts {
		header := "\n\n## " + text.dispatchTaskItems + "\n\n"
		i := strings.LastIndex(c.Description, header)
		if i < 0 {
			continue
		}
		if !deliveredTaskItems(c.Description[i+len(header):]) {
			continue
		}
		snapshot := *c
		card := *c.Card
		card.Description = c.Description[:i]
		snapshot.CardView = &kanban.CardView{Card: &card, Tags: c.Tags}
		if approvalProof(&snapshot, old.Target, old.Head) == old.Proof {
			return true
		}
	}
	return false
}

// correctionDiff 只允许修改已有的普通说明文件。拒绝增删、改名、权限、链接、二进制和混入的代码。
func correctionDiff(ctx context.Context, project, old, head string) bool {
	if !fullGitID.MatchString(old) || !fullGitID.MatchString(head) || old == head {
		return false
	}
	if _, err := gitOutput(ctx, project, "merge-base", "--is-ancestor", old, head); err != nil {
		return false
	}
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--raw", "--numstat", "-z", old, head, "--")
	cmd.Dir = project
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	entries := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	// 每条差异包含 raw 头、文件名和 numstat 一行。线性扫描，不解释任意文件名为参数。
	if len(entries)%3 != 0 {
		return false
	}
	n := len(entries) / 3
	for i := 0; i < n; i++ {
		meta := strings.Fields(entries[i*2])
		name := entries[i*2+1]
		if len(meta) != 5 || meta[0] != ":100644" || meta[1] != "100644" || meta[4] != "M" || strings.HasPrefix(entries[2*n+i], "-\t") {
			return false
		}
		if name != "README.md" && !(strings.HasPrefix(name, "docs/") && strings.HasSuffix(name, ".md")) {
			return false
		}
	}
	return n > 0
}

// returnKind 只解析明确的退回分类。旧宿主没有填写时保留未知状态。
func returnKind(body string) string {
	for line := range strings.SplitSeq(body, "\n") {
		if kind, ok := strings.CutPrefix(strings.TrimSpace(line), "Slate return: "); ok {
			switch kind {
			case "defect", "correction", "merge", "other":
				return kind
			}
		}
	}
	return ""
}
