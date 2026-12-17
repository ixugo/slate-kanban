//go:build !windows

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestPostMergeVerification(t *testing.T) {
	for _, tt := range []struct {
		name, mode, file, script, want string
		diverge, repair, block         bool
	}{
		{"off", "", "feature.py", "", "未配置脚本", true, false, false},
		{"unchanged", "auto", "feature.ts", "exit 7", "目标基线未变", false, false, false},
		{"docs", "auto", "guide.md", "exit 7", "仅文档", true, false, false},
		{"changed", "auto", "feature.ts", `test "$(git rev-parse HEAD)" = "$SLATE_MERGED_SHA" && test -f main.txt && test -f feature.ts && touch generated && echo verified`, "exit 0", true, false, false},
		{"failure", "always", "feature.py", "echo failed; exit 7", "exit 7", false, true, false},
		{"timeout", "always", "feature.py", "sleep 20", "超时", false, false, true},
		{"missing", "always", "feature.py", "", "脚本不存在", false, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			core, human, board, flow := setupMergeTest(t)
			project := board.ProjectPath
			if tt.script != "" {
				path := filepath.Join(project, "verify.sh")
				if err := os.WriteFile(path, []byte("#!/bin/sh\n"+tt.script+"\n"), 0755); err != nil {
					t.Fatal(err)
				}
				mergeTestGit(t, project, "add", "--chmod=+x", "verify.sh")
				mergeTestGit(t, project, "commit", "-m", "script")
			}
			card, source := newMergeTestCard(t, core, human, board, flow)
			mergeTestCommit(t, source, tt.file, "change")
			if tt.diverge {
				mergeTestCommit(t, project, "main.txt", "target")
			}
			host, calls := newReviewHost("passed")
			run := dispatchRun{core: core, host: host, sessions: t.TempDir(), transcripts: &dispatchTranscripts{}}
			if tt.mode != "" {
				run.verification = func(id int64) verificationPolicy {
					if id != board.ID {
						t.Fatal(id)
					}
					return verificationPolicy{project, "verify.sh", tt.mode, 1}
				}
			}
			job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: project}
			err := run.handle(t.Context(), job, nil)
			if (err != nil) != tt.block || calls.Load() != 1 {
				t.Fatalf("err=%v calls=%d", err, calls.Load())
			}
			got, err := core.GetCardDetail(t.Context(), card.ID)
			if err != nil {
				t.Fatal(err)
			}
			head := mergeTestGit(t, project, "rev-parse", "HEAD")
			msg := lastDesktopComment(got)
			if !strings.Contains(msg, tt.want) || !strings.Contains(msg, head) || got.ClaimActive {
				t.Fatalf("%s: %s", head, msg)
			}
			if mergeTestGit(t, project, "status", "--porcelain") != "" {
				t.Fatal("verification dirtied project")
			}
			if tt.name == "changed" {
				view := run.transcripts.view(dispatchTranscriptKey{board.ID, card.ID}, 0)
				if !strings.Contains(view.Text, "verified") {
					t.Fatalf("missing verification output %q", view.Text)
				}
			}
			if tt.repair {
				if got.ColumnID != flow.dev || got.PendingAcceptance || got.Iteration != 1 || got.Branch != "" || got.TargetBranch != card.TargetBranch {
					t.Fatalf("not sent to repair: %+v", got.Card)
				}
				if _, err := os.Stat(source); !os.IsNotExist(err) {
					t.Fatal("old checkout still present")
				}
				mergeTestGit(t, project, "switch", "-c", "elsewhere")
				mergeTestCommit(t, project, "different", "unrelated")
				dev := dispatchJob{project: project, id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("pi")}
				got, err = core.ClaimCard(t.Context(), dev.actor(), card.ID, kanban.ClaimCardInput{EngineerID: dev.engineer.ID, LeaseMinutes: dispatchLeaseMinutes, DesktopDispatch: true})
				if err != nil {
					t.Fatal(err)
				}
				if err := run.pinDevelopmentBase(t.Context(), dev, got); err != nil {
					t.Fatal(err)
				}
				if got.BaseSHA != head || got.TargetBranch != card.TargetBranch {
					t.Fatal("wrong correction target")
				}
			} else if tt.block {
				if got.ColumnID != flow.review || got.PendingAcceptance {
					t.Fatal("blocked verification delivered")
				}
			} else if !got.Done || !got.PendingAcceptance {
				t.Fatal("missing delivery")
			}
		})
	}
}

func TestVerificationSettings(t *testing.T) {
	core, _, board, _ := setupMergeTest(t)
	d := newDesktopDispatch(core, t.TempDir(), nil)
	defer d.close()
	policy := verificationPolicy{board.ProjectPath, "scripts/verify.sh", "auto", 300}
	for _, bad := range []string{"/bin/sh", "../other", "bad\npath", "."} {
		invalid := policy
		invalid.Script = bad
		if err := d.setVerification(t.Context(), board.ID, invalid); err == nil {
			t.Fatal(bad)
		}
	}
	if err := d.setVerification(t.Context(), board.ID, policy); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadDispatchConfig(d.file)
	if err != nil || cfg.Verification[board.ID] != policy {
		t.Fatal(err, cfg)
	}
	if err := d.setVerification(t.Context(), board.ID, verificationPolicy{}); err != nil {
		t.Fatal(err)
	}
	cfg, err = loadDispatchConfig(d.file)
	if err != nil || len(cfg.Verification) > 0 {
		t.Fatal(err, cfg)
	}
}
