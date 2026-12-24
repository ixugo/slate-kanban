package desktop

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"slate-kanban/internal/core/kanban"
)

const cleanupInterval = 2 * time.Minute
const cleanupAttemptTimeout = 30 * time.Second

func eligibleWorktreeCleanup(card *kanban.CardDetail) bool {
	return card != nil && (card.Done || card.PendingAcceptance) && !card.ClaimActive &&
		len(card.MergedCommits) > 0 && strings.HasPrefix(card.Branch, "slate/"+strings.ToLower(card.Key)+"-")
}

// Both native dispatch and local MCP invoke the same exact-receipt recovery.
// The merge is already recorded; cancellation cannot undo it, and a bounded
// cleanup failure never turns a successful handoff into a failed handoff.
type cleanupCore interface {
	GetCardDetail(context.Context, int64) (*kanban.CardDetail, error)
	ListBoards(context.Context) ([]*kanban.Board, error)
}

func cleanupFence(ctx context.Context, core cleanupCore, project string, expected *kanban.CardDetail) func() error {
	return func() error {
		current, err := core.GetCardDetail(ctx, expected.ID)
		if err != nil {
			return err
		}
		if !eligibleWorktreeCleanup(current) || current.Version != expected.Version ||
			current.BoardID != expected.BoardID || current.Key != expected.Key ||
			current.Branch != expected.Branch || current.TargetBranch != expected.TargetBranch ||
			!slices.Equal(current.MergedCommits, expected.MergedCommits) {
			return errors.New("card changed before worktree cleanup")
		}
		boards, err := core.ListBoards(ctx)
		if err != nil {
			return err
		}
		for _, board := range boards {
			if board.ID == current.BoardID && board.ProjectPath == project {
				return nil
			}
		}
		return errors.New("project changed before worktree cleanup")
	}
}

func cleanupFinishedCard(ctx context.Context, core cleanupCore, project string, card *kanban.CardDetail) {
	if !eligibleWorktreeCleanup(card) || !filepath.IsAbs(project) {
		return
	}
	run, stop := context.WithTimeout(context.WithoutCancel(ctx), cleanupAttemptTimeout)
	defer stop()
	if _, err := runIntegrateChecked(run, project, card, 0, cleanupFence(run, core, project, card), "cleanup-reconcile"); err != nil {
		slog.Warn("could not reconcile merged task worktree", "card", card.Key, "error", err)
	}
}

func cleanupRecordedCard(ctx context.Context, core kanban.Core, card *kanban.CardDetail) {
	if !eligibleWorktreeCleanup(card) {
		return
	}
	run, stop := context.WithTimeout(context.WithoutCancel(ctx), cleanupAttemptTimeout)
	defer stop()
	b, err := core.GetBoard(run, card.BoardID)
	if err != nil {
		return
	}
	cleanupFinishedCard(run, core, b.ProjectPath, card)
}

type pendingCleanupReceipt struct {
	ID            int64    `json:"card_id"`
	Key           string   `json:"key"`
	Branch        string   `json:"branch"`
	MergedCommits []string `json:"merged_commits"`
	Cleaned       bool     `json:"cleaned"`
}

// Discover only local integration receipts. Never infer worktree ownership
// from sibling directory names or scan unrelated Git repositories.
func pendingCleanupReceipts(ctx context.Context, project string) []pendingCleanupReceipt {
	if !filepath.IsAbs(project) {
		return nil
	}
	common, err := gitOutput(ctx, project, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || !filepath.IsAbs(common) {
		return nil
	}
	state := filepath.Join(common, "slate-integrations")
	entries, err := os.ReadDir(state)
	if err != nil {
		return nil
	}
	var receipts []pendingCleanupReceipt
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if entry.Type() != 0 || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		file, err := os.Open(filepath.Join(state, entry.Name()))
		if err != nil {
			continue
		}
		// Recovery journals can include many archived paths. Stream only
		// the fields used for discovery instead of capping valid receipts.
		var receipt pendingCleanupReceipt
		err = json.UnmarshalRead(file, &receipt)
		_ = file.Close()
		if err == nil && receipt.ID > 0 && !receipt.Cleaned {
			receipts = append(receipts, receipt)
		}
	}
	return receipts
}

func reconcileWorktreeCleanups(ctx context.Context, core kanban.Core) {
	boards, err := core.ListBoards(ctx)
	if err != nil {
		return
	}
	for _, board := range boards {
		scan, stop := context.WithTimeout(ctx, cleanupAttemptTimeout)
		receipts := pendingCleanupReceipts(scan, board.ProjectPath)
		stop()
		for _, receipt := range receipts {
			if ctx.Err() != nil {
				return
			}
			card, err := core.GetCardDetail(ctx, receipt.ID)
			if err != nil || !eligibleWorktreeCleanup(card) || card.BoardID != board.ID || card.Key != receipt.Key ||
				card.Branch != receipt.Branch || !slices.Equal(card.MergedCommits, receipt.MergedCommits) {
				continue
			}
			// Re-read the project mapping before using a receipt discovered in it.
			b, err := core.GetBoard(ctx, card.BoardID)
			if err != nil || b.ProjectPath != board.ProjectPath {
				continue
			}
			// Repository lock and all destructive-step identity checks are
			// shared with the interactive integration script.
			run, stop := context.WithTimeout(ctx, cleanupAttemptTimeout)
			if _, err := runIntegrateChecked(run, board.ProjectPath, card, 0, cleanupFence(run, core, board.ProjectPath, card), "cleanup-reconcile"); err != nil && run.Err() == nil {
				slog.Warn("could not reconcile pending worktree cleanup", "card", card.Key, "error", err)
			}
			stop()
		}
	}
}

// The startup pass recovers interrupted shutdowns; the timer neither depends
// on dispatch being enabled nor on a user having the task detail open.
func startWorktreeCleanupReconciler(ctx context.Context, core kanban.Core) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if ctx.Err() != nil {
				return
			}
			reconcileWorktreeCleanups(ctx, core)
			timer := time.NewTimer(cleanupInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return done
}
