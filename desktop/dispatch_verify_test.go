//go:build !windows

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

// TestPostMergeVerification 覆盖合入后按需跳过、失败修正及脚本中断。
func TestPostMergeVerification(t *testing.T) {
	for _, tt := range []struct {
		name, mode, file, script, want string
		diverge, repair, block         bool
	}{
		{"off", "", "feature.py", "", "未配置脚本", true, false, false},
		{"unchanged", "auto", "feature.ts", "exit 7", "目标基线未变", false, false, false},
		{"normalized", "auto", "feature.ts", "exit 0", "exit 0", false, false, false},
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
			if tt.name == "unchanged" {
				mergeTestGit(t, source, "commit", "--amend", "-m", "feat: add feature")
			}
			if tt.name == "normalized" {
				mergeTestGit(t, source, "commit", "--amend", "-m", "IMPC-98 add feature")
			}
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
					return verificationPolicy{Project: project, Script: "verify.sh", Mode: tt.mode, Timeout: 1}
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
			if tt.name == "normalized" {
				if subject := mergeTestGit(t, project, "log", "-1", "--format=%s"); subject != "feat: Local integration" {
					t.Fatal(subject)
				}
			}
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

// TestVerificationSettings 验证两个阶段均只接受项目内路径，并允许分别关闭。
func TestVerificationSettings(t *testing.T) {
	core, _, board, _ := setupMergeTest(t)
	d := newDesktopDispatch(core, t.TempDir(), nil)
	defer d.close()
	policy := verificationPolicy{Project: board.ProjectPath, Script: "scripts/verify.sh", Mode: "auto", Timeout: 300}
	for _, bad := range []string{"/bin/sh", "../other", "bad\npath", "."} {
		invalid := policy
		invalid.Script = bad
		if err := d.setVerification(t.Context(), board.ID, invalid); err == nil {
			t.Fatal(bad)
		}
		invalid.Script, invalid.BeforeScript = "", bad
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

// TestLocalMergeChecks 核对候选失败不发布、后验失败不交付，重试只恢复原回执。
func TestLocalMergeChecks(t *testing.T) {
	core, h, b, f := setupMergeTest(t)
	p := b.ProjectPath
	for name, body := range map[string]string{"pass.sh": "test -f feature && test -f target && test \"$(git rev-parse HEAD)\" = \"$SLATE_MERGED_SHA\" && touch local-only", "fail.sh": "exit 7", "slow.sh": "sleep 10"} {
		if err := os.WriteFile(filepath.Join(p, name), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
		mergeTestGit(t, p, "add", "--chmod=+x", name)
	}
	mergeTestGit(t, p, "commit", "-m", "scripts")
	c, dir := newMergeTestCard(t, core, h, b, f)
	head := mergeTestCommit(t, dir, "feature", "ok")
	before := mergeTestCommit(t, p, "target", "ok")
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "tester"}
	held, err := core.ClaimCard(t.Context(), actor, c.ID, kanban.ClaimCardInput{EngineerID: b.Engineers[2].ID})
	if err != nil {
		t.Fatal(err)
	}
	note, err := core.AddComment(t.Context(), actor, c.ID, approvalLine(c.BaseSHA, head))
	if err != nil {
		t.Fatal(err)
	}
	in := mcpapi.MergeRequest{CardID: c.ID, Version: held.Version, Approval: note.ID, Base: c.BaseSHA, Head: head}
	d := newDesktopDispatch(core, t.TempDir(), nil)
	defer d.close()
	tools := localAgentTools(core, &d.transcripts, d)
	policy := verificationPolicy{Project: p, Mode: "always", Timeout: 1}
	for _, script := range []string{"fail.sh", "slow.sh", "missing.sh"} {
		policy.BeforeScript = script
		if err = d.setVerification(t.Context(), b.ID, policy); err != nil {
			t.Fatal(err)
		}
		if _, err = tools.Merge(t.Context(), actor, in); err == nil || mergeTestGit(t, p, "rev-parse", "HEAD") != before {
			t.Fatalf("候选未阻断 %s: %v", script, err)
		}
	}
	policy.BeforeScript, policy.Script = "pass.sh", "fail.sh"
	if err = d.setVerification(t.Context(), b.ID, policy); err != nil {
		t.Fatal(err)
	}
	if _, err = tools.Merge(t.Context(), actor, in); err == nil || !strings.Contains(err.Error(), "exit 7") {
		t.Fatal(err)
	}
	merged := mergeTestGit(t, p, "rev-parse", "HEAD")
	if merged == before || mergeTestGit(t, p, "status", "--porcelain") != "" {
		t.Fatal("合入或隔离失败")
	}
	input := kanban.FinishCardInput{Version: &held.Version, MergedCommits: []string{merged[:6]}}
	if _, err = tools.Verified(t.Context(), actor, c.ID, input); err == nil {
		t.Fatal("失败时仍可交付")
	}
	policy.Script = "pass.sh"
	if err = d.setVerification(t.Context(), b.ID, policy); err != nil {
		t.Fatal(err)
	}
	if _, err = tools.Merge(t.Context(), actor, in); err != nil {
		t.Fatal(err)
	}
	if _, err = tools.Verified(t.Context(), actor, c.ID, input); err != nil || mergeTestGit(t, p, "rev-parse", "HEAD") != merged {
		t.Fatal(err)
	}
	// 失败和超时各一次，恢复时不重复执行已成功的候选检查。
	report, err := core.CardTestRuns(t.Context(), c.ID)
	if err != nil || len(report.Runs) != 5 {
		t.Fatalf("自动计时异常 %+v %v", report, err)
	}
	count := map[string]int{}
	for _, r := range report.Runs {
		count[r.State]++
		if r.EngineerID != held.ClaimEngineerID || r.Agent != actor.Name || strings.Contains(r.Command, ".sh") {
			t.Fatal(r)
		}
	}
	if count["passed"] != 2 || count["failed"] != 2 || count["interrupted"] != 1 {
		t.Fatal(count)
	}
	input.MergedCommits = []string{"000000"}
	if _, err = tools.Verified(t.Context(), actor, c.ID, input); err == nil {
		t.Fatal("可伪造回执")
	}
}
