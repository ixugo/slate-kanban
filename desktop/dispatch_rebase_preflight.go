package desktop

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"slate-kanban/internal/core/kanban"
)

// An authorization snapshot comes exclusively from Git refs in the owned
// repository, never from a review's prose or a model's claimed target.
type developmentGitFence struct {
	project, branch, before, targetRef, target, fork, backupRef string
	mayRebase                                                   bool
	mergeRiskState                                              string
}

var errDevelopmentGitHandoff = errors.New("development Git handoff rejected")

type developmentGitError struct{ reason string }

func (e developmentGitError) Error() string      { return e.reason }
func (e developmentGitError) GetMessage() string { return e.reason }
func (e developmentGitError) Unwrap() error      { return errDevelopmentGitHandoff }
func gitHandoffError(reason string) error        { return developmentGitError{reason} }

func developmentGitPreflight(ctx context.Context, project, dir, branch, before string, card *kanban.CardDetail) (*developmentGitFence, error) {
	// Historical unpinned cards retain their old behavior. Never infer a new
	// target or permit ancestry rewriting for an unowned branch.
	if card.BaseSHA == "" || card.TargetBranch == "" || !ownedTaskBranch(card.Key, branch) {
		return nil, nil
	}
	if card.Branch != branch || !fullGitID.MatchString(card.BaseSHA) || !fullGitID.MatchString(before) || verifyTaskWorktree(ctx, project, dir, branch) != nil {
		return nil, gitHandoffError("task repository, branch or pinned base no longer matches the card")
	}
	targetRef := "refs/heads/" + card.TargetBranch
	if _, err := gitOutput(ctx, project, "check-ref-format", targetRef); err != nil {
		return nil, gitHandoffError("invalid pinned target branch")
	}
	if targetRef == "refs/heads/"+branch {
		return nil, gitHandoffError("task branch must differ from the pinned target")
	}
	target, err := gitOutput(ctx, project, "rev-parse", "--verify", targetRef+"^{commit}")
	source, sourceErr := gitOutput(ctx, project, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if err != nil || sourceErr != nil || source != before || !fullGitID.MatchString(target) {
		return nil, gitHandoffError("could not verify the original task and target refs")
	}
	for _, head := range []string{before, target} {
		if _, err := gitOutput(ctx, project, "merge-base", "--is-ancestor", card.BaseSHA, head); err != nil {
			return nil, gitHandoffError("source or target no longer contains the recorded base")
		}
	}
	fork, err := gitOutput(ctx, project, "merge-base", target, before)
	if err != nil || !fullGitID.MatchString(fork) {
		return nil, gitHandoffError("could not verify a common task/target ancestor")
	}
	f := &developmentGitFence{project: project, branch: branch, before: before, targetRef: targetRef, target: target, fork: fork, mayRebase: fork != target && fork != before}
	if f.mayRebase {
		check, cancel := context.WithTimeout(ctx, 2*time.Second)
		f.mergeRiskState = mergeRisk(check, project, target, before)
		cancel()
		// Pin the original source for recovery, even if a subsequent rebase
		// rewrites it and Git expires the reflog. Never mutate the source ref.
		f.backupRef = fmt.Sprintf("refs/slate/rebase-checkpoints/%d/%s", card.ID, before)
		got, err := gitOutput(ctx, project, "rev-parse", "--verify", f.backupRef)
		if err != nil {
			if _, err = gitOutput(ctx, project, "update-ref", f.backupRef, before, strings.Repeat("0", len(before))); err != nil {
				return nil, gitHandoffError("could not preserve the original task HEAD before rebase")
			}
		} else if got != before {
			return nil, gitHandoffError("original task checkpoint no longer matches")
		}
	}
	return f, nil
}

func (f *developmentGitFence) prompt() string {
	if f == nil || !f.mayRebase {
		return ""
	}
	return fmt.Sprintf("\nHost-verified Git rebase authorization (this task only): original task HEAD %s, fixed local target %s at %s, read-only merge preflight: %s. You may rebase this owned task branch onto that exact target, resolve conflicts and rerun affected checks; keep prior task changes. Do not modify the target branch or the backup ref. Independent review and publication still follow. If no rebase is needed, ordinary development is also valid.", f.before, f.targetRef, f.target, f.mergeRiskState)
}

func (f *developmentGitFence) verifyTarget(ctx context.Context) (string, error) {
	current, err := gitOutput(ctx, f.project, "rev-parse", "--verify", f.targetRef+"^{commit}")
	if err != nil || !fullGitID.MatchString(current) {
		return "", gitHandoffError("pinned target branch disappeared")
	}
	if _, err = gitOutput(ctx, f.project, "merge-base", "--is-ancestor", f.target, current); err != nil {
		return "", gitHandoffError("pinned target was rewritten during development")
	}
	return current, nil
}

// diffPaths reads Git's NUL-separated paths without shell or human text parsing.
func diffPaths(ctx context.Context, dir, from, to string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", from, to, "--")
	cmd.Dir = dir
	b, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), nil
}

func (f *developmentGitFence) preservesTaskChanges(ctx context.Context, dir, base, head string) error {
	// This is only a path-level guard against wholesale replacement, not proof
	// that prior behavior survived. The durable checkpoint preserves the actual
	// old source, and independent review decides semantic correctness.
	original, err := diffPaths(ctx, dir, f.fork, f.before)
	changed, err2 := diffPaths(ctx, dir, base, head)
	if err != nil || err2 != nil {
		return gitHandoffError("could not compare rewritten task changes")
	}
	seen := make(map[string]bool, len(changed))
	for _, p := range changed {
		if p != "" {
			seen[p] = true
		}
	}
	var paths []string
	for _, p := range original {
		if p != "" {
			paths = append(paths, p)
			if seen[p] {
				return nil
			}
		}
	}
	if len(paths) == 0 {
		return nil
	}
	args := append([]string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--quiet", f.before, base, "--"}, paths...)
	if _, err := gitOutput(ctx, dir, args...); err != nil {
		return gitHandoffError("rewritten branch discarded its prior task changes without a related replacement")
	}
	return nil
}

func (f *developmentGitFence) verifiedHead(ctx context.Context, dir string) (head, ancestor string, rewritten bool, err error) {
	if verifyTaskWorktree(ctx, f.project, dir, f.branch) != nil {
		return "", "", false, gitHandoffError("task worktree or branch changed during development")
	}
	if _, err := f.verifyTarget(ctx); err != nil {
		return "", "", false, err
	}
	head, err = gitOutput(ctx, dir, "rev-parse", "HEAD")
	if err != nil || !fullGitID.MatchString(head) {
		return "", "", false, gitHandoffError("could not confirm the development HEAD")
	}
	ancestor = f.before
	if _, err = gitOutput(ctx, dir, "merge-base", "--is-ancestor", f.before, head); err != nil {
		if !f.mayRebase {
			return "", "", false, gitHandoffError("task history was rewritten without a host-verified rebase target")
		}
		if _, err = gitOutput(ctx, dir, "merge-base", "--is-ancestor", f.target, head); err != nil {
			return "", "", false, gitHandoffError("rewritten task does not contain the host-verified target commit")
		}
		if got, err := gitOutput(ctx, f.project, "rev-parse", "--verify", f.backupRef); err != nil || got != f.before {
			return "", "", false, gitHandoffError("original task checkpoint was removed or replaced")
		}
		ancestor = f.target
		rewritten = true
	}
	return head, ancestor, rewritten, nil
}

func (f *developmentGitFence) readyCommit(ctx context.Context, dir, message string) (string, error) {
	head, ancestor, rewritten, err := f.verifiedHead(ctx, dir)
	if err != nil {
		return "", err
	}
	// Ordinary ready-without-work retains the existing undelivered semantics.
	// A rewritten or otherwise changed Git result gets the distinct Git diagnosis.
	unchanged := head == f.before && dispatchUnchanged(ctx, dir, f.branch, f.before) == nil
	head, err = dispatchReadyCommit(ctx, dir, f.branch, f.before, ancestor, f.fork, message)
	if err != nil {
		if unchanged {
			return "", err
		}
		return "", gitHandoffError("task result must be a clean commit on its owned branch with verified history")
	}
	base, err := f.verifyFinalRange(ctx, dir, head)
	if err != nil {
		return "", err
	}
	if rewritten {
		if err := f.preservesTaskChanges(ctx, dir, base, head); err != nil {
			return "", err
		}
	}
	btree, err := gitOutput(ctx, dir, "rev-parse", base+"^{tree}")
	htree, err2 := gitOutput(ctx, dir, "rev-parse", head+"^{tree}")
	if err != nil || err2 != nil || btree == htree {
		return "", gitHandoffError("the task branch has no committed changes relative to the target")
	}
	return head, nil
}

// A superseded run saves verified partial work, not a ready handoff. Do not
// require a finished task delta or path overlap here: fresh feedback may
// legitimately invalidate the old implementation.
func (f *developmentGitFence) saveSuperseded(ctx context.Context, dir, message string) error {
	_, ancestor, _, err := f.verifiedHead(ctx, dir)
	if err != nil {
		return err
	}
	head, err := dispatchCommitAfter(ctx, dir, f.branch, f.before, ancestor, message)
	if err != nil {
		return err
	}
	_, err = f.verifyFinalRange(ctx, dir, head)
	return err
}

func (f *developmentGitFence) verifyFinalRange(ctx context.Context, dir, head string) (string, error) {
	if verifyTaskWorktree(ctx, f.project, dir, f.branch) != nil {
		return "", gitHandoffError("task worktree or branch changed during commit")
	}
	if actual, err := gitOutput(ctx, f.project, "rev-parse", "--verify", "refs/heads/"+f.branch+"^{commit}"); err != nil || actual != head {
		return "", gitHandoffError("task branch ref changed during commit")
	}
	current, err := f.verifyTarget(ctx)
	if err != nil {
		return "", err
	}
	base, err := gitOutput(ctx, dir, "merge-base", current, head)
	if err != nil {
		return "", gitHandoffError("could not verify the final task range against the pinned target")
	}
	// Check ALL commits unique to the task, even if the old HEAD is an
	// ancestor. A direct merge of target into source must not bypass linear
	// history validation. Merges already reachable from target are excluded.
	if merges, err := gitOutput(ctx, dir, "rev-list", "--merges", current+".."+head); err != nil || merges != "" {
		return "", gitHandoffError("task contains merge commits instead of a linear task history")
	}
	return base, nil
}
