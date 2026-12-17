package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"slate-kanban/internal/core/kanban"
)

// Only explicit directives count. Branch names mentioned in prose or examples
// must never redirect publication.
var baseDirective = regexp.MustCompile(`(?im)^[ \t]*(?:slate-base|base_branch|基础分支|基线分支)[ \t]*[:：=][ \t]*([^\r\n]+)`)

func developmentBase(ctx context.Context, project string, sources ...string) (string, string, error) {
	real, err := filepath.EvalSymlinks(project)
	if err != nil {
		return "", "", fmt.Errorf("invalid project_path: %w", err)
	}
	root, err := gitOutput(ctx, real, "rev-parse", "--show-toplevel")
	if err != nil || filepath.Clean(root) != filepath.Clean(real) {
		return "", "", errors.New("project_path must point to the Git repository root")
	}
	var name string
	for _, source := range sources {
		if m := baseDirective.FindStringSubmatch(source); m != nil {
			name = strings.TrimSpace(m[1])
			break
		}
	}
	if name == "" {
		name, _ = gitOutput(ctx, real, "config", "--local", "--get", "slate.baseBranch")
	}
	if name == "" {
		ref, err := gitOutput(ctx, real, "symbolic-ref", "-q", "HEAD")
		if err != nil || !strings.HasPrefix(ref, "refs/heads/") {
			return "", "", errors.New("detached HEAD: no current development branch")
		}
		name = ref
	}
	name = strings.TrimPrefix(name, "refs/heads/")
	ref := "refs/heads/" + name
	if _, err = gitOutput(ctx, real, "check-ref-format", ref); err != nil {
		return "", "", fmt.Errorf("invalid base branch %q", name)
	}
	sha, err := gitOutput(ctx, real, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", "", fmt.Errorf("base branch %q has no commit (empty repository or missing local branch)", name)
	}
	return name, sha, nil
}

// Reserve the immutable base with the card's lease and version before creating
// local objects. A restart can finish the checkout from that exact commit.
func (d *dispatchRun) pinDevelopmentBase(ctx context.Context, job dispatchJob, c *kanban.CardDetail) error {
	if job.review || c.BaseSHA != "" {
		return nil
	}
	branch := c.Branch
	if branch == "" {
		branch = "slate/" + strings.ToLower(c.Key) + "-desktop"
		if c.Iteration > 0 {
			branch += fmt.Sprintf("-r%d", c.Iteration+1)
		}
	}
	if _, err := gitOutput(ctx, job.project, "show-ref", "--verify", "refs/heads/"+branch); err == nil {
		// Historical cards can resume, but never infer their original target.
		if c.Branch == "" {
			return errors.New("existing task branch is not linked to this card")
		}
		return nil
	}
	if c.Branch != "" {
		return fmt.Errorf("linked task branch %s is missing; preserving existing task state", c.Branch)
	}
	dir, err := taskWorktreePath(job.project, c.Key)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dir); !os.IsNotExist(err) {
		return fmt.Errorf("existing task workspace needs attention: %s", dir)
	}
	var sources []string
	if c.Iteration > 0 && c.TargetBranch != "" {
		sources = append(sources, "slate-base: "+c.TargetBranch)
	}
	for i := len(c.Comments) - 1; i >= 0; i-- {
		if c.Comments[i].AuthorKind == string(kanban.ActorHuman) {
			sources = append(sources, c.Comments[i].Body)
		}
	}
	sources = append(sources, c.Description, c.ColumnInstruction, job.projectDescription)
	name, sha, err := developmentBase(ctx, job.project, sources...)
	if err != nil {
		return err
	}
	next, err := d.core.UpdateCard(ctx, job.actor(), job.id, kanban.UpdateCardInput{Branch: &branch, TargetBranch: name, BaseSHA: sha, Version: &c.Version})
	if err != nil {
		return err
	}
	c.Card = next
	return nil
}

func checkIntegrationTarget(ctx context.Context, project string, c *kanban.CardDetail) error {
	if c.TargetBranch == "" || c.BaseSHA == "" {
		return errors.New("missing original task baseline; automatic merge paused")
	}
	ref, err := gitOutput(ctx, project, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		return errors.New("detached HEAD: merge paused")
	}
	if ref != "refs/heads/"+c.TargetBranch {
		return fmt.Errorf("merge paused: expected %s, current %s", c.TargetBranch, strings.TrimPrefix(ref, "refs/heads/"))
	}
	if _, err = gitOutput(ctx, project, "merge-base", "--is-ancestor", c.BaseSHA, ref); err != nil {
		return errors.New("target no longer contains the recorded task baseline")
	}
	return nil
}
