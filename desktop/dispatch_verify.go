package desktop

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"

	"slate-kanban/internal/core/kanban"
)

// Only the private desktop bridge can authorize a repository script.
type verificationPolicy struct {
	BeforeScript string `json:"before_script,omitempty"`
	Project      string `json:"project"`
	Script       string `json:"script"`
	Mode         string `json:"mode"`
	Timeout      int    `json:"timeout"`
}

// configured 表示用户在本机为项目启用了至少一个脚本。
func (p verificationPolicy) configured() bool { return p.BeforeScript != "" || p.Script != "" }

// valid 只接受项目内的相对路径和有界超时，不接受命令行。
func (p verificationPolicy) valid() bool {
	return (p.Mode == "always" || p.Mode == "auto") && p.Timeout >= 1 && p.Timeout <= 3600 &&
		validScript(p.Script) && validScript(p.BeforeScript)
}

// validScript 留空关闭该阶段，脚本实际可执行性在隔离检出后判断。
func validScript(path string) bool {
	return path == "" || (len(path) <= 512 && filepath.IsLocal(path) && !strings.ContainsAny(path, "\r\n\x00`") && filepath.Clean(path) != ".")
}

// setVerification 只允许通过桌面私有桥接更新验证配置。
func (d *desktopDispatch) setVerification(ctx context.Context, id int64, p verificationPolicy) error {
	d.control.Lock()
	defer d.control.Unlock()
	if d.closed {
		return errors.New("desktop dispatch is shutting down")
	}
	if p.configured() {
		if !p.valid() {
			return &dispatchSettingsError{"profile", "invalid verification policy"}
		}
		b, err := d.core.BoardSnapshot(ctx, id)
		if err != nil || !filepath.IsAbs(b.ProjectPath) || b.ProjectPath != p.Project {
			return &dispatchSettingsError{"profile", "project path changed"}
		}
		if p.Script != "" {
			p.Script = filepath.Clean(p.Script)
		}
		if p.BeforeScript != "" {
			p.BeforeScript = filepath.Clean(p.BeforeScript)
		}
	}
	d.mu.Lock()
	cfg := d.config
	cfg.Verification = maps.Clone(cfg.Verification)
	d.mu.Unlock()
	if cfg.Verification == nil {
		cfg.Verification = map[int64]verificationPolicy{}
	}
	if !p.configured() {
		delete(cfg.Verification, id)
	} else {
		cfg.Verification[id] = p
	}
	return d.applyConfig(cfg)
}

type integrationReceipt struct {
	Verification  string   `json:"verification,omitempty"`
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

// policy 读取最新本机策略，未配置时兼容原来的无脚本流程。
func (d *dispatchRun) policy(id int64) verificationPolicy {
	if d.verification != nil {
		return d.verification(id)
	}
	return verificationPolicy{}
}

// verifyIntegration 复核任务仍归当前工程师后，再验证实际合入提交。
func (d *dispatchRun) verifyIntegration(ctx context.Context, job dispatchJob, card *kanban.CardDetail, r integrationReceipt, reviewed string) (string, bool, error) {
	p := d.policy(card.BoardID)
	if p.Script != "" {
		current, err := d.checkJob(ctx, job)
		if err != nil {
			return "", false, err
		}
		if current.Version != card.Version || !sameDispatchFeedback(current.Comments, card.Comments, job.actor().Name) {
			return "", false, errDispatchSuperseded
		}
	}
	return d.postCheck(ctx, job.project, card, r, reviewed, p)
}

// postCheck 让桌面调度和本地 MCP 共用同一套跳过条件与脚本执行规则。
func (d *dispatchRun) postCheck(ctx context.Context, project string, card *kanban.CardDetail, r integrationReceipt, reviewed string, p verificationPolicy) (string, bool, error) {
	prefix := fmt.Sprintf("合并后验证 · `%s`", r.Head)
	if p.Script == "" {
		return prefix + " · 未执行（未配置脚本）", false, nil
	}
	if !p.valid() || p.Project != project {
		return "", false, errors.New("合并已完成，验证配置或项目路径已变化，请在项目设置中重新确认")
	}
	prefix += fmt.Sprintf(" · `%s`", p.Script)
	if p.Mode == "auto" && !needsRepairCheck(card, true) {
		if docsOnly(ctx, project, r.Before, r.Head) {
			return prefix + " · 未执行（仅文档变更）", false, nil
		}
		if r.Head == reviewed && r.Before == card.BaseSHA {
			return prefix + " · 未执行（目标基线未变，合入提交与审查提交一致）", false, nil
		}
	}
	return d.runCheck(ctx, card, r.Head, p, "post-merge", prefix)
}

// runCheck 在候选或实际合入提交的独立检出内执行可信脚本，避免污染主工作区。
func (d *dispatchRun) runCheck(ctx context.Context, card *kanban.CardDetail, head string, p verificationPolicy, stage, prefix string) (string, bool, error) {
	dir, err := os.MkdirTemp("", "slate-verify-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(dir)
	tree := filepath.Join(dir, "checkout")
	if _, err = gitOutput(ctx, p.Project, "worktree", "add", "--detach", "--", tree, head); err != nil {
		return "", false, fmt.Errorf("无法检出验证提交 %s: %w", head, err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = gitOutput(cleanup, p.Project, "worktree", "remove", "--force", "--", tree)
	}()
	script := filepath.Join(tree, p.Script)
	// Only a regular, tracked executable in the merged snapshot can run.
	real, err := filepath.EvalSymlinks(script)
	root, rootErr := filepath.EvalSymlinks(tree)
	if err != nil || rootErr != nil || real != filepath.Join(root, p.Script) {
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
	log, err := os.CreateTemp(logs, fmt.Sprintf("%d-%s-*.log", card.ID, head[:12]))
	if err != nil {
		return "", false, err
	}
	defer log.Close()
	run, cancel := context.WithTimeout(ctx, time.Duration(p.Timeout)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(run, script)
	cmd.Dir = tree
	cmd.Env = append(cmd.Environ(), "PATH="+desktopHostPath(os.Args[0]), "SLATE_MERGED_SHA="+head)
	configureDispatchProcess(cmd)
	cmd.WaitDelay = 3 * time.Second
	capture := newDispatchOutput()
	stream, finish := d.transcripts.start(run, dispatchTranscriptKey{card.BoardID, card.ID}, "verification", dispatchProfile{Host: "Go"})
	output := mirrorDispatchOutput(stream, capture)
	cmd.Stdout, cmd.Stderr = output, output
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: card.ClaimedBy}
	tracked, err := d.core.StartTestRun(run, actor, kanban.StartTestInput{
		CardID: card.ID, RequestID: uuid.NewString(), Revision: head, Command: stage,
		Scope: "verification", Environment: runtime.GOOS + "-" + runtime.GOARCH, Desktop: true,
	})
	if err != nil {
		finish(err)
		return "", false, err
	}
	start := time.Now()
	if err = cmd.Start(); err != nil {
		finish(err)
		return "", false, errors.Join(fmt.Errorf("%s · 无法启动脚本: %w", prefix, err), d.endVerification(ctx, actor, tracked, -1))
	}
	untrack := hostTrackerFrom(run).add(cmd.Process.Pid)
	err = cmd.Wait()
	finish(err)
	untrack()
	code := cmd.ProcessState.ExitCode()
	if run.Err() != nil || (err != nil && code == 0) {
		code = -1
	}
	if timingErr := d.endVerification(ctx, actor, tracked, code); timingErr != nil {
		return "", false, errors.Join(err, timingErr)
	}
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
		return prefix + " · 失败，请修复失败原因。", true, nil
	}
	return prefix + " · 通过", false, nil
}

// endVerification 给取消后的收尾单独留出时间，避免将已停止的进程继续显示为运行中。
func (d *dispatchRun) endVerification(ctx context.Context, actor kanban.Actor, r kanban.TestRun, code int) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	in := kanban.FinishTestInput{CardID: r.CardID, RunID: r.ID, Interrupted: code < 0, Desktop: true}
	if code >= 0 {
		in.ExitCode = &code
	}
	_, err := d.core.FinishTestRun(cleanup, actor, in)
	return err
}
