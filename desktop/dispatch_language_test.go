package desktop

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

// 界面切换语言后，下一次派发的规划、研发和审查都应要求宿主按该语言输出，
// 桌面端追加的提交说明和任务项标题也应使用同一种语言。
func TestDesktopDispatchUsesWebViewLanguage(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	lang := newDesktopLanguage(t.TempDir())
	const origin = "http://127.0.0.1:7070"
	handler := lang.wrap(origin, http.NotFoundHandler())
	run := dispatchRun{core: core, sessions: t.TempDir(), text: lang.text}
	for _, tt := range []struct {
		code, language, heading, commitFormat string
		plan, summary, review                 string
	}{
		{"en", "English", "Task items", "Commit: `%s`.", "Development plan", "Implemented", "Review passed"},
		{"zh-CN", "Simplified Chinese (简体中文)", "任务项", "提交：`%s`。", "研发方案", "已实现", "审查通过"},
		{"zh-TW", "Traditional Chinese (繁體中文)", "任務項", "提交：`%s`。", "研發方案", "已實作", "審查通過"},
		{"ja", "Japanese (日本語)", "タスク項目", "コミット：`%s`。", "開発計画", "実装済み", "レビュー合格"},
	} {
		t.Run(tt.code, func(t *testing.T) {
			ctx := t.Context()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, origin+lang.path, strings.NewReader(tt.code))
			req.Header.Set("Origin", origin)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			if response.Code != http.StatusNoContent {
				t.Fatal("failed to switch the WebView language")
			}
			const description = "Existing description"
			const historicalComment = "Existing comment"
			card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Implementation", Description: description, ColumnID: flow.dev})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := core.AddComment(ctx, human, card.ID, historicalComment); err != nil {
				t.Fatal(err)
			}
			items := "- [x] " + tt.summary
			outcomes := []string{"plan", "ready, reported or blocked", "plan", "passed, failed or waiting"}
			calls := 0
			run.host = func(_ context.Context, _ dispatchProfile, dir, prompt string, readOnly bool, session dispatchSession) (dispatchReply, error) {
				if strings.Contains(prompt, historyPromptRules) {
					return historyIDs(), nil
				}
				if calls >= len(outcomes) {
					t.Fatal("unexpected extra host call")
				}
				if readOnly {
					if outcomes[calls] != "plan" || !strings.Contains(prompt, "in "+tt.language) || strings.Contains(prompt, "Outcome must be") {
						t.Fatal("incorrect advisory planning prompt")
					}
					calls++
					return dispatchReply{}, postPlanForTest(session.planURL, card.ID, tt.plan)
				}
				for _, want := range []string{
					"Use " + tt.language + ` for all human-facing text in "summary" and "items"`,
					`Return only a final JSON object with string properties "outcome", "summary" and "items".`,
					"Outcome must be " + outcomes[calls] + ".",
					"Keep JSON field names and outcome values unchanged.",
				} {
					if !strings.Contains(prompt, want) {
						t.Errorf("host call %d lacks %q", calls+1, want)
					}
				}
				calls++

				if calls == 2 {
					if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("implementation "+tt.code), 0o600); err != nil {
						return dispatchReply{}, err
					}
					return dispatchReply{Outcome: "ready", Summary: tt.summary, Items: items}, nil
				}
				return dispatchReply{Outcome: "passed", Items: "Regression N/A: text fixture only", Summary: tt.review}, nil
			}
			job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			if err := run.handle(ctx, job, nil); err != nil {
				t.Fatal(err)
			}
			got, err := core.GetCardDetail(ctx, card.ID)
			if err != nil {
				t.Fatal(err)
			}
			head, err := gitOutput(ctx, board.ProjectPath, "rev-parse", got.Branch)
			if err != nil || len(head) < 6 {
				t.Fatalf("no confirmed commit: %q (%v)", head, err)
			}
			if want := tt.summary + "\n\n" + fmt.Sprintf(tt.commitFormat, head[:6]); lastDesktopComment(got) != want {
				t.Errorf("handoff comment = %q, want %q", lastDesktopComment(got), want)
			}
			if want := description + "\n\n## " + tt.heading + "\n\n" + items; got.Description != want {
				t.Errorf("description = %q, want %q", got.Description, want)
			}
			if got.ColumnID != flow.review || len(got.Comments) < 3 || got.Comments[0].Body != historicalComment || got.Comments[2].Body != tt.plan {
				t.Fatal("development must hand off without altering previous comments or the host's plan")
			}

			job.review, job.engineer = true, *board.Engineers[2]
			if err := run.handle(ctx, job, nil); err != nil {
				t.Fatal(err)
			}
			got, err = core.GetCardDetail(ctx, card.ID)
			if err != nil || !got.PendingAcceptance || !got.Done || calls != len(outcomes) {
				t.Fatalf("unexpected review handoff: calls=%d err=%v", calls, err)
			}
			// 审查通过后桌面端先留审查证据（末尾带审批行），合并完成后再留一条合并说明，两条都跟随界面语言（合并提交列表由看板核心追加）。
			if len(got.Comments) < 2 || !strings.HasPrefix(got.Comments[len(got.Comments)-2].Body, tt.review+"\n\n"+approvalLinePrefix) ||
				!strings.HasPrefix(lastDesktopComment(got), desktopTexts[tt.code].dispatchMerged+"\n\n") || len(got.MergedCommits) != 1 {
				t.Fatalf("review evidence or merge note is not localized: %q", lastDesktopComment(got))
			}
		})
	}
}

// 新产生的派发异常说明随界面语言显示：项目路径缺失和正式执行结果无法确认两类，
// 后者不再要求人贴恢复码，只留一条说明。
func TestDesktopDispatchLocalizesFailureComments(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	for _, tt := range []struct {
		code, project, formal string
	}{
		{"en", "absolute local project path", "ended without a confirmed result"},
		{"zh-CN", "绝对路径", "没有给出可确认的结果"},
		{"zh-TW", "絕對路徑", "沒有給出可確認的結果"},
		{"ja", "絶対パス", "確認できる結果を返さずに終了"},
	} {
		for _, failure := range []struct{ name, want string }{
			{"missing-project", tt.project}, {"formal-run", tt.formal},
		} {
			t.Run(tt.code+"/"+failure.name, func(t *testing.T) {
				ctx := t.Context()
				card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Execution failure", ColumnID: flow.dev})
				if err != nil {
					t.Fatal(err)
				}
				job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
				run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts[tt.code] }}
				run.host = func(_ context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
					if strings.Contains(prompt, "Outcome must be keywords.") {
						return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
					}
					if strings.Contains(prompt, "Outcome must be related.") {
						return dispatchReply{Outcome: "related", Summary: "[]"}, nil
					}
					if failure.name != "formal-run" {
						t.Error("host should not start")
					}
					if readOnly {
						return dispatchReply{Outcome: "plan", Summary: "Prepared plan"}, nil
					}
					return dispatchReply{}, errUnconfirmedRun
				}
				if failure.name == "missing-project" {
					job.project = "relative-project"
				}
				if err := run.handle(ctx, job, nil); err == nil {
					t.Fatal("expected dispatch failure")
				}
				got, err := core.GetCardDetail(ctx, card.ID)
				if err != nil {
					t.Fatal(err)
				}
				if comment := lastDesktopComment(got); got.ClaimActive || got.ColumnID != flow.dev || !strings.Contains(comment, failure.want) {
					t.Errorf("unexpected failure comment or state: %q", comment)
				}
			})
		}
	}
}
