package desktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"slate-kanban/internal/core/kanban"
)

// 预检只提供风险提示，单项 Git 异常不能无限占用后台扫描。
const reviewCheckTimeout = 10 * time.Second

type reviewResult struct {
	kanban.ReviewRisk
	project, branch, targetBranch, base string
}
type reviewCache map[int64]*reviewResult

// reviewRefs 每项目一次读取本地分支，避免每张卡重复查询同一目标。复杂度 O(分支数)。
func reviewRefs(ctx context.Context, project string) map[string]string {
	refs := map[string]string{}
	root, err := filepath.EvalSymlinks(project)
	if err != nil || !filepath.IsAbs(root) {
		return refs
	}
	top, err := gitOutput(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil || filepath.Clean(top) != root {
		return refs
	}
	out, err := gitOutput(ctx, root, "for-each-ref", "--format=%(refname:strip=2) %(objectname)", "refs/heads")
	if err != nil {
		return refs
	}
	for line := range strings.SplitSeq(out, "\n") {
		name, oid, ok := strings.Cut(line, " ")
		if ok && fullGitID.MatchString(oid) {
			refs[name] = oid
		}
	}
	return refs
}

// scan 每轮替换只读结果，已离队的卡不再占用缓存。仅对新目标或新任务提交运行预检。
func (prev reviewCache) scan(ctx context.Context, batch map[string][]kanban.Card) reviewCache {
	next := reviewCache{}
	for project, cards := range batch {
		read, cancel := context.WithTimeout(ctx, reviewCheckTimeout)
		refs := reviewRefs(read, project)
		cancel()
		for _, c := range cards {
			if ctx.Err() != nil {
				return next
			}
			target, head := refs[c.TargetBranch], refs[c.Branch]
			if old := prev[c.ID]; old != nil && old.project == project && old.branch == c.Branch && old.targetBranch == c.TargetBranch && old.base == c.BaseSHA && old.Head == head && old.Target == target {
				next[c.ID] = old
				continue
			}
			check, stop := context.WithTimeout(ctx, reviewCheckTimeout)
			risk := inspectReview(check, project, c, target, head)
			stop()
			next[c.ID] = &reviewResult{risk, project, c.Branch, c.TargetBranch, c.BaseSHA}
		}
	}
	return next
}

// inspectReview 仅用已解析的本地提交，区分共改和真实合并冲突，异常不视为通过。
func inspectReview(ctx context.Context, project string, c kanban.Card, target, head string) kanban.ReviewRisk {
	r := kanban.ReviewRisk{Head: head, Target: target, State: "unknown"}
	if target == "" || head == "" || !fullGitID.MatchString(c.BaseSHA) || !ownedTaskBranch(c.Key, c.Branch) {
		return r
	}
	if _, err := gitOutput(ctx, project, "merge-base", "--is-ancestor", c.BaseSHA, target); err != nil {
		return r
	}
	fork, err := gitOutput(ctx, project, "merge-base", target, head)
	if err != nil {
		return r
	}
	p := preflightReport{Target: target, Head: head, Fork: fork}
	if p.sharedPaths(ctx, project) != nil {
		return r
	}
	r.Shared, r.Truncated = p.Shared, p.Truncated
	if target == fork {
		r.State = "clean"
		return r
	}
	r.State = mergeRisk(ctx, project, target, head)
	return r
}

// mergeRisk 将试合并产生的对象写到临时目录，不动仓库引用、索引与工作树。遇到外部合并驱动时不执行。
func mergeRisk(ctx context.Context, project, target, head string) string {
	_, err := gitOutput(ctx, project, "config", "--get-regexp", "^merge\\..*\\.driver$")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return "unknown"
	}
	objects, err := gitOutput(ctx, project, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil || strings.ContainsRune(objects, os.PathListSeparator) {
		return "unknown"
	}
	tmp, err := os.MkdirTemp("", "slate-review-objects-")
	if err != nil {
		return "unknown"
	}
	defer os.RemoveAll(tmp)
	cmd := exec.CommandContext(ctx, "git", "merge-tree", "--write-tree", target, head)
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "GIT_OBJECT_DIRECTORY="+tmp, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+objects, "GIT_NO_LAZY_FETCH=1")
	err = cmd.Run()
	if err == nil {
		return "clean"
	}
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "conflict"
	}
	return "unknown"
}

// watchReviewQueue 独立串行扫描，调度锁仅用于复制输入和替换结果，慢仓库不会阻塞派发。
func (s *dispatchSchedule) watchReviewQueue(ctx context.Context) {
	tick := time.NewTicker(dispatchRefreshInterval)
	defer tick.Stop()
	var cache reviewCache
	for {
		cache = cache.scan(ctx, s.reviewBatch())
		s.mu.Lock()
		s.reviewRisks = cache
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// reviewBatch 仅复制当前参与派发且尚未领取的审查卡，扫描复杂度 O(活动看板的卡数)。
func (s *dispatchSchedule) reviewBatch() map[string][]kanban.Card {
	s.mu.Lock()
	defer s.mu.Unlock()
	batch := map[string][]kanban.Card{}
	reserved := map[int64]bool{}
	for _, id := range s.active {
		reserved[id] = true
	}
	for _, board := range s.boards {
		project := board.snapshot.ProjectPath
		for _, v := range board.snapshot.Cards {
			if v.BoardID == board.snapshot.ID && v.ColumnID == board.flow.review && !v.ClaimActive && !reserved[v.ID] && !v.HumanOnly && !v.HumanGate && !v.PendingAcceptance && v.TargetBranch != "" && ownedTaskBranch(v.Key, v.Branch) {
				batch[project] = append(batch[project], *v.Card)
			}
		}
	}
	return batch
}
