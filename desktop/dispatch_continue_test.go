package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

const continueThread = "7b6acdb1-143f-4f6f-99bc-57ef77417e7d"

func TestDispatchRecoverableContinuation(t *testing.T) {
	for _, scenario := range []string{"ready", "exhausted", "blocked", "feedback", "no-session", "format-then-continue", "host-fault", "lease-lost"} {
		t.Run(scenario, func(t *testing.T) {
			core, human, board, flow := newDispatchTestBoard(t)
			ctx := t.Context()
			card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Continue task", ColumnID: flow.dev})
			original := card.Description
			calls := 0
			var firstDir, firstSession string
			run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, dir, prompt string, ro bool, session dispatchSession) (dispatchReply, error) {
				if ro {
					t.Fatal("unexpected read-only dispatch")
				}
				calls++
				if calls == 1 {
					firstDir, firstSession = dir, session.dir
					if scenario != "no-session" {
						if err := session.rememberThread(continueThread); err != nil {
							t.Fatal(err)
						}
					}
					if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("pending work\n"), 0600); err != nil {
						t.Fatal(err)
					}
					if scenario == "blocked" {
						return dispatchReply{Outcome: "blocked", Summary: "External approval required"}, nil
					}
					if scenario == "format-then-continue" {
						return parseDispatchReply([]byte(`{"outcome":"ready","summary":"not ready","items":{} }`))
					}
					if scenario == "feedback" {
						if _, err := core.AddComment(ctx, human, card.ID, "Updated user requirement"); err != nil {
							t.Fatal(err)
						}
					}
					if scenario == "lease-lost" {
						if _, err := core.ReleaseCard(ctx, human, card.ID); err != nil {
							t.Fatal(err)
						}
					}
				} else {
					if dir != firstDir || session.dir != firstSession || session.dir == "" {
						t.Fatal("worktree/session changed")
					}
					if scenario == "format-then-continue" && calls == 2 {
						if !session.receiptOnly || !strings.Contains(prompt, "FORMAT CORRECTION") {
							t.Fatal("expected formatting correction")
						}
						return dispatchReply{Outcome: "continue", Summary: "Fixed setup; next run test"}, nil
					}
					if scenario == "host-fault" {
						return dispatchReply{}, errHostCrashed
					}
					if session.receiptOnly || !strings.Contains(prompt, "CONTINUATION") {
						t.Fatal("continuation lost normal permissions or context")
					}
					if _, err := os.Stat(filepath.Join(dir, "feature.txt")); err != nil {
						t.Fatal(err)
					}
					if scenario == "ready" || scenario == "format-then-continue" {
						if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("complete implementation\n"), 0600); err != nil {
							t.Fatal(err)
						}
						return dispatchReply{Outcome: outcomeReady, Summary: "Implementation and test verified", Items: "- [x] Implemented", DeliveryScope: &kanban.DeliveryScope{Kind: "full"}}, nil
					}
				}
				return dispatchReply{Outcome: "continue", Summary: "Prepared fixture; next start isolated instance and run checks"}, nil
			}}
			job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			err := run.handle(ctx, job, nil)
			got, getErr := core.GetCardDetail(ctx, card.ID)
			if getErr != nil {
				t.Fatal(getErr)
			}
			switch scenario {
			case "ready", "format-then-continue":
				want := 2
				if scenario == "format-then-continue" {
					want = 3
				}
				if err != nil || calls != want || got.ColumnID != flow.review || got.ClaimActive {
					t.Fatalf("did not hand off: calls=%d err=%v col=%d", calls, err, got.ColumnID)
				}
			case "exhausted":
				if !errors.Is(err, errDispatchBlocked) || calls != 4 || got.ColumnID != flow.dev || got.ClaimActive || got.Description != original || got.ReviewLoop == nil || !got.ReviewLoop.GuardPending || got.ReviewLoop.Total != 0 || got.ReviewLoop.Validation == nil || got.ReviewLoop.Validation.Kind != kanban.ContinuationGuardKind || !strings.Contains(lastDesktopComment(got), "next start isolated") {
					t.Fatalf("budget not visible: calls=%d err=%v note=%q", calls, err, lastDesktopComment(got))
				}
			case "blocked":
				if !errors.Is(err, errDispatchBlocked) || calls != 1 || got.ColumnID != flow.dev || !strings.Contains(lastDesktopComment(got), "External approval required") {
					t.Fatalf("external blocked retried: calls=%d err=%v", calls, err)
				}
			case "feedback":
				if calls != 1 || got.ColumnID != flow.dev || got.ClaimActive || strings.Contains(got.Description, "## Task items") {
					t.Fatalf("stale handoff: calls=%d col=%d err=%v", calls, got.ColumnID, err)
				}
			case "host-fault":
				if calls != 2 || err == nil || got.ColumnID != flow.dev || got.ClaimActive {
					t.Fatalf("host fault was retried as continuation: calls=%d err=%v", calls, err)
				}
			case "no-session", "lease-lost":
				if calls != 1 || got.ColumnID != flow.dev || got.ClaimActive {
					t.Fatalf("continued without native session: calls=%d col=%d err=%v", calls, got.ColumnID, err)
				}
			}
		})
	}
}

func TestDispatchReviewRecoverableContinuation(t *testing.T) {
	for _, scenario := range []string{"passed", "waiting", "exhausted", "format-then-continue", "dirty-checkout"} {
		t.Run(scenario, func(t *testing.T) {
			core, human, board, flow := setupMergeTest(t)
			card, source := newMergeTestCard(t, core, human, board, flow)
			mergeTestCommit(t, source, "feature.txt", "implementation\n")
			calls := 0
			var firstDir, firstSession string
			run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, dir, prompt string, ro bool, session dispatchSession) (dispatchReply, error) {
				calls++
				if calls == 1 {
					firstDir, firstSession = dir, session.dir
					if err := session.rememberThread(continueThread); err != nil {
						t.Fatal(err)
					}
					if scenario == "waiting" {
						return dispatchReply{Outcome: "waiting", Summary: "Physical access missing"}, nil
					}
					if scenario == "dirty-checkout" {
						if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("unauthorized review change"), 0600); err != nil {
							t.Fatal(err)
						}
					}
					if scenario == "format-then-continue" {
						return parseDispatchReply([]byte(`{"outcome":"continue","summary":"Next test","items":{}}`))
					}
				} else {
					if scenario == "format-then-continue" && calls == 2 {
						if !session.receiptOnly || session.reviewURL != "" || !strings.Contains(prompt, "FORMAT CORRECTION") {
							t.Fatal("review correction retained writing capability")
						}
						return dispatchReply{Outcome: "continue", Summary: "Inspected; next independent checks"}, nil
					}
					if dir != firstDir || session.dir != firstSession || ro || session.receiptOnly || !strings.Contains(prompt, "CONTINUATION") {
						t.Fatal("review did not resume same checkout normally")
					}
					if scenario == "passed" || scenario == "format-then-continue" {
						return dispatchReply{Outcome: "passed", Summary: "Independent checks passed", Items: "Regression N/A: text fixture only"}, nil
					}
				}
				return dispatchReply{Outcome: "continue", Summary: "Inspected implementation; next run independent checks"}, nil
			}}
			job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			err := run.handle(t.Context(), job, nil)
			got, getErr := core.GetCardDetail(t.Context(), card.ID)
			if getErr != nil {
				t.Fatal(getErr)
			}
			switch scenario {
			case "passed", "format-then-continue":
				want := 2
				if scenario == "format-then-continue" {
					want = 3
				}
				if err != nil || calls != want || !got.PendingAcceptance {
					t.Fatalf("review not passed: calls=%d err=%v detail=%+v", calls, err, got)
				}
			case "waiting":
				if err != nil || calls != 1 || got.ColumnID != flow.inbox {
					t.Fatalf("review waiting not immediate: calls=%d err=%v col=%d", calls, err, got.ColumnID)
				}
			case "dirty-checkout":
				if err == nil || calls != 1 || got.ColumnID != flow.review || got.PendingAcceptance || got.ClaimActive {
					t.Fatalf("review modified worktree then continued: calls=%d err=%v", calls, err)
				}
			case "exhausted":
				if !errors.Is(err, errDispatchBlocked) || calls != 4 || got.ColumnID != flow.review || got.ClaimActive || got.ReviewLoop == nil || !got.ReviewLoop.GuardPending || got.ReviewLoop.Total != 0 || got.ReviewLoop.Validation == nil || got.ReviewLoop.Validation.Kind != kanban.ContinuationGuardKind {
					t.Fatalf("review budget not parked: calls=%d err=%v col=%d note=%q", calls, err, got.ColumnID, lastDesktopComment(got))
				}
			}
		})
	}
}

func TestLocalDispatchHostContinuationResumesNativeThread(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	bin := t.TempDir()
	t.Setenv("HOME", bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	const script = `#!/bin/sh
prompt=$(cat)
resume=0
thread=0
receipt=
while [ "$#" -gt 0 ]; do
 case "$1" in
  resume) resume=1 ;;
  ` + continueThread + `) thread=1 ;;
  --output-last-message) shift; receipt="$1" ;;
 esac
 shift
done
[ -n "$receipt" ] || exit 4
if [ "$resume" = 0 ]; then
 printf 'pending' > feature.txt
 printf '%s\n' '{"type":"thread.started","thread_id":"` + continueThread + `"}'
 printf '%s' '{"outcome":"continue","summary":"Created fixture; next complete test","items":"","replies":null,"delivery_scope":null}' > "$receipt"
else
 [ "$thread" = 1 ] && [ "$(cat feature.txt)" = pending ] || exit 5
 case "$prompt" in *CONTINUATION*) ;; *) exit 6;; esac
 printf 'complete' > feature.txt
 printf '%s' '{"outcome":"ready","summary":"Implementation verified","items":"- [x] Test passed","replies":null,"delivery_scope":{"kind":"full"}}' > "$receipt"
fi
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Native continue", ColumnID: flow.dev})
	run := dispatchRun{core: core, sessions: t.TempDir(), host: localDispatchHost}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.review || got.ClaimActive {
		t.Fatalf("native session not resumed: %+v %v", got, err)
	}
	// An absent remembered thread must be rejected before spawning a new CLI.
	if _, err := localDispatchHost(t.Context(), testDispatchProfile("codex"), bin, "continue", true, dispatchSession{dir: t.TempDir(), mustResume: true}); !errors.Is(err, errHostNoSession) {
		t.Fatalf("missing native session not rejected: %v", err)
	}
}

func TestContinuationReceiptDoesNotClaimDelivery(t *testing.T) {
	valid := dispatchReply{Outcome: outcomeContinue, Summary: "Prepared fixture; next run test"}
	if err := validateContinuationReceipt(valid); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []dispatchReply{
		{Outcome: outcomeContinue},
		{Outcome: outcomeContinue, Summary: "Next test", Items: "- [x] Done"},
		{Outcome: outcomeContinue, Summary: "Next test", Replies: []kanban.ReworkItem{{ID: "R1-01", Text: "Verified"}}},
		{Outcome: outcomeContinue, Summary: "Next test", DeliveryScope: &kanban.DeliveryScope{Kind: "full"}},
	} {
		if validateContinuationReceipt(bad) == nil {
			t.Fatalf("accepted delivery fields on continuation: %+v", bad)
		}
	}
}
