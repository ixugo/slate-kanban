package desktop

import (
	"context"
	"fmt"
	"io/fs"
	"os/exec"
	"path"
	"slices"
	"strings"

	"slate-kanban/internal/core/kanban"
)

// Check Git objects, never the developer's working directory. A checked-in file
// is reproducible evidence of inclusion, not proof that its assertions suffice.
func parseLegacyRegression(evidence string) ([]regressionReceipt, error) {
	var result []regressionReceipt
	for line := range strings.Lines(evidence) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("验收证据格式无效，请逐行声明测试文件")
		}
		path := strings.TrimSpace(value)
		switch key {
		case "Regression N/A":
			if path != "" && strings.TrimSpace(evidence) == line {
				return []regressionReceipt{{Kind: "not_applicable", Reason: path}}, nil
			}
			return nil, fmt.Errorf("非行为变更豁免需单独说明")
		case "Regression file", "Regression reuse":
			if !validRegressionPath(path) {
				return nil, fmt.Errorf("回归测试路径无效")
			}
			kind := "file"
			if key == "Regression reuse" {
				kind = "reuse"
			}
			result = append(result, regressionReceipt{Kind: kind, Path: path})
		default:
			return nil, fmt.Errorf("验收证据类型无效，非行为变更豁免需单独说明")
		}
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("验收未通过，缺少关联回归证据，请在 items 声明 Regression file、Regression reuse 或非行为变更的 Regression N/A 理由")
	}
	return result, nil
}
func validRegressionPath(path string) bool {
	return path != "." && fs.ValidPath(path) && !strings.ContainsAny(path, "\\\x00\r\n")
}

// Use the exact task-only range also used by integration, not the original
// card creation base. A legitimate rebase imports target-only changes which
// are not newly implemented regression evidence for this task.
func reviewRegressionBase(ctx context.Context, project string, card *kanban.CardDetail, head string) (string, error) {
	if card == nil || card.BaseSHA == "" {
		return "", nil
	}
	if card.TargetBranch == "" {
		return card.BaseSHA, nil
	} // historical unpinned behavior
	if !fullGitID.MatchString(head) || !fullGitID.MatchString(card.BaseSHA) || !ownedTaskBranch(card.Key, card.Branch) {
		return "", fmt.Errorf("cannot verify regression range: invalid task history")
	}
	target, err := gitOutput(ctx, project, "rev-parse", "--verify", "refs/heads/"+card.TargetBranch+"^{commit}")
	if err != nil || !fullGitID.MatchString(target) {
		return "", fmt.Errorf("cannot verify regression range: recorded target is unavailable")
	}
	if _, err = gitOutput(ctx, project, "merge-base", "--is-ancestor", card.BaseSHA, target); err != nil {
		return "", fmt.Errorf("cannot verify regression range: recorded target no longer contains base")
	}
	base, err := gitOutput(ctx, project, "merge-base", target, head)
	if err != nil || !fullGitID.MatchString(base) {
		return "", fmt.Errorf("cannot verify regression range: no common ancestor")
	}
	return base, nil
}

func validateReviewRegressionReceipt(ctx context.Context, project, dir string, card *kanban.CardDetail, head string, reply dispatchReply) error {
	if reply.Outcome != "passed" {
		return nil
	}
	base, err := reviewRegressionBase(ctx, project, card, head)
	if err != nil {
		return err
	}
	if base == "" || base == head {
		return nil
	}
	if err = verifyReceiptRegression(ctx, dir, base, head, reply); err != nil {
		return structuredFormat("regression evidence must describe the actual task-only range (target-only files are reuse): " + err.Error())
	}
	return nil
}

func verifyReceiptRegression(ctx context.Context, dir, base, head string, reply dispatchReply) error {
	if reply.structured != nil {
		return verifyRegressionEntries(ctx, dir, base, head, reply.structured.Regression)
	}
	return verifyRegressionFiles(ctx, dir, base, head, reply.Items)
}
func verifyRegressionFiles(ctx context.Context, dir, base, head, evidence string) error {
	entries, err := parseLegacyRegression(evidence)
	if err != nil {
		return err
	}
	return verifyRegressionEntries(ctx, dir, base, head, entries)
}
func verifyRegressionEntries(ctx context.Context, dir, base, head string, entries []regressionReceipt) error {
	_, err := resolveRegressionEntries(ctx, dir, base, head, entries)
	return err
}

// Only known executable test conventions are suitable for automatic classification.
// Unusual fixtures/scripts remain supported by the historical explicit contract.
func automaticRegressionPath(name string) bool {
	base := strings.ToLower(path.Base(name))
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if slices.Contains([]string{".go", ".py", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".rs", ".java", ".kt", ".cs", ".rb", ".swift", ".dart", ".php", ".sh", ".bash", ".ps1", ".cpp", ".c", ".cc"}, ext) {
		if strings.HasPrefix(stem, "test_") || strings.HasPrefix(stem, "test-") || strings.HasSuffix(stem, "-test") || strings.HasSuffix(stem, "_test") || strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") || strings.HasSuffix(stem, "_spec") || strings.HasSuffix(stem, "test") && slices.Contains([]string{".java", ".kt", ".cs", ".swift", ".php"}, ext) {
			return true
		}

	}
	return false
}

func resolveRegressionEntries(ctx context.Context, dir, base, head string, entries []regressionReceipt) ([]regressionReceipt, error) {
	var resolved []regressionReceipt
	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.Kind == "not_applicable" && len(entries) == 1 && strings.TrimSpace(entry.Reason) != "" {
			return []regressionReceipt{entry}, nil
		}
		path := entry.Path
		if (entry.Kind != "file" && entry.Kind != "reuse" && entry.Kind != "auto") || !validRegressionPath(path) {
			return nil, fmt.Errorf("回归测试声明无效")
		}
		key := entry.Kind + " " + path
		if seen[key] {
			continue
		}
		seen[key] = true
		out, err := gitOutput(ctx, dir, "--literal-pathspecs", "ls-tree", "-z", head, "--", path)
		if err != nil || !(strings.HasPrefix(out, "100644 blob ") || strings.HasPrefix(out, "100755 blob ")) || !strings.HasSuffix(out, "\t"+path+"\x00") {
			return nil, fmt.Errorf("回归测试文件未进入任务提交 %q，请检查忽略规则和临时目录", path)
		}
		if entry.Kind == "auto" && !automaticRegressionPath(path) {
			return nil, fmt.Errorf("regression_paths: %q 不是可识别的测试文件；请提供实际独立执行的测试路径", path)
		}
		if entry.Kind == "file" || entry.Kind == "auto" {
			cmd := exec.CommandContext(ctx, "git", "--literal-pathspecs", "diff", "--quiet", base, head, "--", path)
			cmd.Dir = dir
			err := cmd.Run()
			if err != nil && (cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1) {
				return nil, fmt.Errorf("无法核对回归文件的任务差异 %q", path)
			}
			if entry.Kind == "auto" {
				entry.Kind = "reuse"
				if err != nil {
					entry.Kind = "file"
				}
			} else if err == nil {
				return nil, fmt.Errorf("未确认回归文件在本任务中新增或修改 %q", path)
			}
		}
		resolved = append(resolved, entry)
	}
	if len(resolved) == 0 {
		return nil, fmt.Errorf("验收未通过，缺少关联回归证据：请提供 regression_paths 或仅非行为变更的 regression_exemption")
	}
	return resolved, nil
}
