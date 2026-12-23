package desktop

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/stores/blobfs"
)

func TestDispatchScreenshotCorrection(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(blobfs.New(t.TempDir()), blobfs.New(t.TempDir())))
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Screenshots", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
	var attempts int
	var staging string
	png := []byte("\x89PNG\r\n\x1a\nslate-test")
	run.host = func(_ context.Context, _ dispatchProfile, dir, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		attempts++
		reply := dispatchReply{Outcome: outcomeReady, Summary: "[未贴](file:///tmp/small-sample0.png)", Items: "- [x] Done"}
		if attempts == 1 {
			if err := os.WriteFile(filepath.Join(dir, "done.txt"), []byte("done"), 0600); err != nil {
				t.Fatal(err)
			}
			return reply, nil
		}
		match := regexp.MustCompile(`directly in ("[^"]+")`).FindStringSubmatch(prompt)
		if len(match) != 2 || !strings.Contains(prompt, "Rejected screenshot references") {
			t.Fatalf("missing correction prompt")
		}
		staging, err = strconv.Unquote(match[1])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staging, "shot.png"), png, 0600); err != nil {
			t.Fatal(err)
		}
		reply.Summary = "<!-- slate-delivery:preview -->\n![未贴](slate-upload:shot.png) ![重复](slate-upload:shot.png)"
		return reply, nil
	}
	job := dispatchJob{id: card.ID, boardID: board.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.review || attempts != 2 {
		t.Fatalf("handoff: %v, attempts %d", err, attempts)
	}
	if _, err = os.Stat(staging); !os.IsNotExist(err) {
		t.Fatal("staging directory retained")
	}
	var body string
	for _, comment := range got.Comments {
		body += comment.Body
	}
	refs := regexp.MustCompile(`/api/v1/attachments/([0-9a-f]{32})`).FindAllStringSubmatch(body, -1)
	if len(refs) != 2 || refs[0][1] != refs[1][1] || strings.Contains(body, "file:") || strings.Contains(body, "slate-upload:") {
		t.Fatal(body)
	}
	item, data, err := core.GetAttachment(ctx, refs[0][1])
	if err != nil || item.BoardID != board.ID || !bytes.Equal(data, png) {
		t.Fatalf("missing persisted screenshot %v", err)
	}
}

func TestDispatchRejectsUnstagedScreenshots(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	run := dispatchRun{}
	for _, ref := range []string{"file:///tmp/local.png", "slate-upload:../secret.png", "slate-upload:missing.png", "slate-upload:/etc/passwd"} {
		reply := dispatchReply{Summary: "![preview](" + ref + ")"}
		if err := run.uploadScreenshots(t.Context(), dispatchJob{}, root, &reply); err == nil {
			t.Errorf("accepted %s", ref)
		}
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere.png"), filepath.Join(dir, "link.png")); err == nil {
		if _, err := readScreenshot(root, "link.png"); err == nil {
			t.Fatal("followed symlink")
		}
	}
}

func TestDispatchScreenshotCorrectionAfterContinuation(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(blobfs.New(t.TempDir()), blobfs.New(t.TempDir())))
	ctx := t.Context()
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Continue screenshot", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	var staging string
	png := []byte("\x89PNG\r\n\x1a\nslate-fixture")
	run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, dir, prompt string, _ bool, session dispatchSession) (dispatchReply, error) {
		calls++
		if calls == 1 {
			if err := session.rememberThread(continueThread); err != nil {
				t.Fatal(err)
			}
			match := regexp.MustCompile(`directly in ("[^"]+")`).FindStringSubmatch(prompt)
			if len(match) != 2 {
				t.Fatal("staging missing")
			}
			staging, _ = strconv.Unquote(match[1])
			if err := os.WriteFile(filepath.Join(staging, "first.png"), png, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "done.txt"), []byte("implementation"), 0600); err != nil {
				t.Fatal(err)
			}
			return dispatchReply{Outcome: outcomeContinue, Summary: "Initial screenshot captured; next check state ![first](slate-upload:first.png)"}, nil
		}
		if _, err := os.Stat(filepath.Join(staging, "first.png")); err != nil {
			t.Fatal("staging was recreated")
		}
		reply := dispatchReply{Outcome: outcomeReady, Summary: "![missing](slate-upload:second.png)", Items: "- [x] Complete"}
		if calls == 2 {
			return reply, nil
		}
		if calls != 3 || !strings.Contains(prompt, "Rejected screenshot references") || session.receiptOnly || !session.mustResume {
			t.Fatal("missing same-session screenshot correction")
		}
		if err := os.WriteFile(filepath.Join(staging, "second.png"), png, 0600); err != nil {
			t.Fatal(err)
		}
		reply.Summary = "![first](slate-upload:first.png) ![second](slate-upload:second.png)"
		return reply, nil
	}}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.review || calls != 3 {
		t.Fatalf("screenshot retry failed: err=%v calls=%d", err, calls)
	}
	if strings.Contains(lastDesktopComment(got), "slate-upload:") || !strings.Contains(lastDesktopComment(got), "/api/v1/attachments/") {
		t.Fatalf("screenshot was not persisted: %q", lastDesktopComment(got))
	}
}
