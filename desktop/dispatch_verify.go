package desktop

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"slate-kanban/internal/core/kanban"
)

// Only the private desktop bridge can authorize a repository script.
type verificationPolicy struct {
	Project string `json:"project"`
	Script  string `json:"script"`
	Mode    string `json:"mode"`
	Timeout int    `json:"timeout"`
}

func (p verificationPolicy) valid() bool {
	return (p.Mode == "always" || p.Mode == "auto") && p.Timeout >= 1 && p.Timeout <= 3600 &&
		len(p.Script) <= 512 && filepath.IsLocal(p.Script) && !strings.ContainsAny(p.Script, "\r\n\x00`") && filepath.Clean(p.Script) != "."
}

func (d *desktopDispatch) setVerification(ctx context.Context, id int64, p verificationPolicy) error {
	d.control.Lock()
	defer d.control.Unlock()
	if d.closed {
		return errors.New("desktop dispatch is shutting down")
	}
	if p.Script != "" {
		if !p.valid() {
			return &dispatchSettingsError{"profile", "invalid verification policy"}
		}
		b, err := d.core.BoardSnapshot(ctx, id)
		if err != nil || !filepath.IsAbs(b.ProjectPath) || b.ProjectPath != p.Project {
			return &dispatchSettingsError{"profile", "project path changed"}
		}
		p.Script = filepath.Clean(p.Script)
	}
	d.mu.Lock()
	cfg := d.config
	cfg.Verification = maps.Clone(cfg.Verification)
	d.mu.Unlock()
	if cfg.Verification == nil {
		cfg.Verification = map[int64]verificationPolicy{}
	}
	if p.Script == "" {
		delete(cfg.Verification, id)
	} else {
		cfg.Verification[id] = p
	}
	return d.applyConfig(cfg)
}

type integrationReceipt struct {
	SharedPaths   []string `json:"shared_paths,omitempty"`
	Head          string   `json:"head"`
	Before        string   `json:"before"`
	MergedCommits []string `json:"merged_commits"`
}

const verificationFailed = "<!-- slate-desktop:verification-failed -->"

// Repaired conflicts and failed checks need a fresh run even on a fast-forward.
func needsRepairCheck(card *kanban.CardDetail, includeConflict bool) bool {
	for i := len(card.Comments) - 1; i >= 0; i-- {
		m := commentMarker(card.Comments[i])
		if m == completedReview {
			break
		}
		if m == verificationFailed || includeConflict && strings.HasPrefix(m, mergeConflictPrefix) {
			return true
		}
	}
	return false
}

func docsOnly(ctx context.Context, project, before, head string) bool {
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-renames", "--name-only", "-z", before, head, "--")
	cmd.Dir = project
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return false
	}
	for _, path := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".md", ".rst", ".adoc":
		default:
			return false
		}
	}
	return true
}

// A non-zero exit is a test failure. Setup errors never launch a repair agent.
func (d *dispatchRun) verifyIntegration(ctx context.Context, job dispatchJob, card *kanban.CardDetail, r integrationReceipt, reviewed string) (string, bool, error) {
	var p verificationPolicy
	if d.verification != nil {
		p = d.verification(card.BoardID)
	}
	prefix := fmt.Sprintf("合并后验证 · `%s`", r.Head)
	if p.Script == "" {
		return prefix + " · 未执行（未配置脚本）", false, nil
	}
	if !p.valid() || p.Project != job.project {
		return "", false, errors.New("合并已完成，验证配置或项目路径已变化，请在项目设置中重新确认")
	}
	prefix += fmt.Sprintf(" · `%s`", p.Script)
	if p.Mode == "auto" && !needsRepairCheck(card, true) {
		if docsOnly(ctx, job.project, r.Before, r.Head) {
			return prefix + " · 未执行（仅文档变更）", false, nil
		}
		if r.Head == reviewed && r.Before == card.BaseSHA {
			return prefix + " · 未执行（目标基线未变，合入提交与审查提交一致）", false, nil
		}
	}
	current, err := d.checkJob(ctx, job)
	if err != nil {
		return "", false, err
	}
	if current.Version != card.Version || !sameHumanComments(current.Comments, card.Comments) {
		return "", false, errDispatchPlanSuperseded
	}
	dir, err := os.MkdirTemp("", "slate-verify-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(dir)
	tree := filepath.Join(dir, "checkout")
	if _, err = gitOutput(ctx, job.project, "worktree", "add", "--detach", "--", tree, r.Head); err != nil {
		return "", false, fmt.Errorf("无法检出验证提交 %s: %w", r.Head, err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = gitOutput(cleanup, job.project, "worktree", "remove", "--force", "--", tree)
	}()
	script := filepath.Join(tree, p.Script)
	// Only a regular, tracked executable in the merged snapshot can run.
	real, err := filepath.EvalSymlinks(script)
	root, _ := filepath.EvalSymlinks(tree)
	if err != nil || real != filepath.Join(root, p.Script) {
		return "", false, fmt.Errorf("%s · 脚本不存在或包含符号链接", prefix)
	}
	if _, err = gitOutput(ctx, tree, "--literal-pathspecs", "ls-files", "--error-unmatch", "--", p.Script); err != nil {
		return "", false, fmt.Errorf("%s · 脚本未纳入 Git", prefix)
	}
	info, err := os.Stat(script)
	if err != nil || !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("%s · 必须指定普通文件", prefix)
	}
	if _, err = exec.LookPath(script); err != nil {
		return "", false, fmt.Errorf("%s · 脚本不可执行", prefix)
	}
	logs := filepath.Join(d.sessions, "verification")
	if err = os.MkdirAll(logs, 0700); err != nil {
		return "", false, err
	}
	log, err := os.CreateTemp(logs, fmt.Sprintf("%d-%s-*.log", card.ID, r.Head[:12]))
	if err != nil {
		return "", false, err
	}
	defer log.Close()
	run, cancel := context.WithTimeout(ctx, time.Duration(p.Timeout)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(run, script)
	cmd.Dir = tree
	cmd.Env = append(cmd.Environ(), "PATH="+desktopHostPath(os.Args[0]), "SLATE_MERGED_SHA="+r.Head)
	configureDispatchProcess(cmd)
	cmd.WaitDelay = 3 * time.Second
	capture := newDispatchOutput()
	stream, finish := d.transcripts.start(run, dispatchTranscriptKey{card.BoardID, card.ID}, "verification", dispatchProfile{Host: "Go"})
	output := mirrorDispatchOutput(stream, capture)
	cmd.Stdout, cmd.Stderr = output, output
	start := time.Now()
	if err = cmd.Start(); err != nil {
		finish(err)
		return "", false, fmt.Errorf("%s · 无法启动脚本: %w", prefix, err)
	}
	untrack := hostTrackerFrom(run).add(cmd.Process.Pid)
	err = cmd.Wait()
	finish(err)
	untrack()
	if _, writeErr := log.Write(capture.Bytes()); writeErr != nil {
		return "", false, writeErr
	}
	prefix += fmt.Sprintf(" · %d ms · exit %d · 本机日志 `verification/%s`", time.Since(start).Milliseconds(), cmd.ProcessState.ExitCode(), filepath.Base(log.Name()))
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if run.Err() != nil {
		return "", false, fmt.Errorf("%s · 超时（%d 秒）", prefix, p.Timeout)
	}
	if err != nil {
		if cmd.ProcessState.ExitCode() <= 0 {
			return "", false, fmt.Errorf("%s · 异常中断: %w", prefix, err)
		}
		return prefix + " · 失败。保留合入记录，进入修正迭代。请修复失败原因并重新提交审查。", true, nil
	}
	return prefix + " · 通过", false, nil
}
