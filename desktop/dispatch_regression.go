package desktop

import (
	"context"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"
)

// Check Git objects, never the developer's working directory. A checked-in file
// is reproducible evidence of inclusion, not proof that its assertions suffice.
func verifyRegressionFiles(ctx context.Context, dir, base, head, evidence string) error {
	declared := false
	seen := map[string]bool{}
	for line := range strings.Lines(evidence) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !ok {
			return fmt.Errorf("验收证据格式无效，请逐行声明测试文件")
		}
		path := strings.TrimSpace(value)
		if key == "Regression N/A" && path != "" && strings.TrimSpace(evidence) == strings.TrimSpace(line) {
			return nil
		}
		if key != "Regression file" && key != "Regression reuse" {
			return fmt.Errorf("验收证据类型无效 %q，非行为变更豁免需单独说明", key)
		}
		if path == "." || !fs.ValidPath(path) || strings.ContainsAny(path, "\\\x00") {
			return fmt.Errorf("回归测试路径无效 %q", path)
		}
		if seen[line] {
			continue
		}
		seen[line] = true
		// A literal pathspec prevents a glob or a folder from standing in for a file.
		out, err := gitOutput(ctx, dir, "--literal-pathspecs", "ls-tree", "-z", head, "--", path)
		if err != nil || !(strings.HasPrefix(out, "100644 blob ") || strings.HasPrefix(out, "100755 blob ")) || !strings.HasSuffix(out, "\t"+path+"\x00") {
			return fmt.Errorf("回归测试文件未进入任务提交 %q，请检查忽略规则和临时目录", path)
		}
		if key == "Regression file" {
			cmd := exec.CommandContext(ctx, "git", "--literal-pathspecs", "diff", "--quiet", base, head, "--", path)
			cmd.Dir = dir
			if err := cmd.Run(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
				return fmt.Errorf("未确认回归文件在本任务中新增或修改 %q", path)
			}
		}
		declared = true
	}
	if !declared {
		return fmt.Errorf("验收未通过，缺少关联回归证据，请在 items 声明 Regression file、Regression reuse 或非行为变更的 Regression N/A 理由")
	}
	return nil
}
