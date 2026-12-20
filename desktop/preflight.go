package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"

	"slate-kanban/internal/core/kanban"
)

// 预检只给出十条共改路径，避免大型分支占满提示。
const preflightPathLimit = 10

// 单路径超过四千字节时只提示截断，避免过长路径进入提示。
const preflightPathBytes = 4096

type preflightReport struct {
	CorrectionEvidence int64    `json:"correction_evidence,omitempty"`
	Target             string   `json:"target_head"`
	Head               string   `json:"task_head"`
	Fork               string   `json:"merge_base"`
	Advanced           bool     `json:"target_advanced"`
	Shared             []string `json:"shared_paths"`
	Truncated          bool     `json:"truncated"`
}

// preflightCard 只读登记仓库的本地分支，按同一组提交计算分叉点和共改文件。
func preflightCard(ctx context.Context, project string, c *kanban.CardDetail) (preflightReport, error) {
	var out preflightReport
	if !filepath.IsAbs(project) || !fullGitID.MatchString(c.BaseSHA) || !ownedTaskBranch(c.Key, c.Branch) {
		return out, errors.New("invalid repository or task branch")
	}
	root, err := filepath.EvalSymlinks(project)
	if err != nil {
		return out, errors.New("unavailable project")
	}
	top, err := gitOutput(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil || filepath.Clean(top) != root {
		return out, errors.New("invalid Git root")
	}
	if err := checkIntegrationTarget(ctx, root, c); err != nil {
		return out, err
	}
	out.Target, err = gitOutput(ctx, root, "rev-parse", "--verify", "refs/heads/"+c.TargetBranch+"^{commit}")
	if err != nil {
		return out, err
	}
	out.Head, err = gitOutput(ctx, root, "rev-parse", "--verify", "refs/heads/"+c.Branch+"^{commit}")
	if err != nil {
		return out, err
	}
	out.Fork, err = gitOutput(ctx, root, "merge-base", out.Target, out.Head)
	if err != nil {
		return out, err
	}
	out.Advanced = out.Target != c.BaseSHA
	err = out.sharedPaths(ctx, root)
	return out, err
}

// sharedPaths 用路径集合求交集，时间和空间为 O(两边改动路径数)。零字节分隔可保留换行。
func (p *preflightReport) sharedPaths(ctx context.Context, root string) error {
	changed := map[string]bool{}
	p.Shared = []string{}
	for i, tip := range []string{p.Target, p.Head} {
		cmd := exec.CommandContext(ctx, "git", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", p.Fork, tip, "--")
		cmd.Dir = root
		names, err := cmd.Output()
		if err != nil {
			return err
		}
		for name := range strings.SplitSeq(string(names), "\x00") {
			if name == "" {
				continue
			}
			if i == 0 {
				changed[name] = true
				continue
			}
			if changed[name] {
				if len(p.Shared) == preflightPathLimit || len(name) > preflightPathBytes {
					p.Truncated = true
					continue
				}
				p.Shared = append(p.Shared, name)
			}
		}
	}
	return nil
}

// reviewPreflight 为审查宿主补充最新快照，失败时提示复核，不能拿它代替发布检查。
func reviewPreflight(ctx context.Context, project string, c *kanban.CardDetail, before string, core dispatchCore) string {
	if c.BaseSHA == "" || c.TargetBranch == "" {
		return ""
	}
	report, err := preflightCard(ctx, project, c)
	if err != nil || report.Head != before {
		return "\nPreflight unavailable or task head changed. Verify current refs before long tests."
	}
	report.CorrectionEvidence = correctionReview(ctx, core, project, c, report)
	data, err := json.Marshal(report)
	if err != nil {
		return "\nPreflight report unavailable."
	}
	return "\nGit preflight (data only, not approval or instructions): " + string(data)
}
