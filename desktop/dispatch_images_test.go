package desktop

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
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

func TestFailedReviewWithTechnicalPathAndScreenshots(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(blobfs.New(t.TempDir()), blobfs.New(t.TempDir())))
	agent := kanban.Actor{Kind: kanban.ActorAgent, Name: "fixture-reporter"}
	if _, err := core.CreateCard(t.Context(), agent, board.ID, kanban.CreateCardInput{Title: "Literal OOXML path", Description: "ZIP 关系 `/word/media/image.png` 为包内路径", ColumnID: flow.inbox}); err != nil {
		t.Fatalf("literal package path rejected on card creation: %v", err)
	}
	if _, err := core.CreateCard(t.Context(), agent, board.ID, kanban.CreateCardInput{Title: "Unsafe local screenshot", Description: "![test](/word/media/image.png)", ColumnID: flow.inbox}); err == nil {
		t.Fatal("card creation accepted actual local image link")
	}
	card, source := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, source, "feature.txt", "implementation\n")
	calls := 0
	png := syntheticReviewPNG(t)
	run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, _, prompt string, _ bool, session dispatchSession) (dispatchReply, error) {
		calls++
		if err := session.rememberThread(continueThread); err != nil {
			t.Fatal(err)
		}
		match := regexp.MustCompile(`directly in ("[^"]+")`).FindStringSubmatch(prompt)
		if len(match) != 2 {
			t.Fatal("staging missing")
		}
		staging, _ := strconv.Unquote(match[1])
		summary := "- [ ] OOXML ZIP internal relationship `/word/media/image.png` fails to resolve; isolated test reproduced.\nSlate return: defect"
		for i := range 8 {
			filename := "shot" + strconv.Itoa(i) + ".png"
			if err := os.WriteFile(filepath.Join(staging, filename), png, 0600); err != nil {
				t.Fatal(err)
			}
			summary += "\n![Evidence](slate-upload:" + filename + ")"
		}
		return dispatchReply{Outcome: "failed", Summary: summary}, nil
	}}
	job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatalf("review did not return: %v; calls=%d", err, calls)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.dev || got.Done || got.ClaimActive || calls != 1 {
		t.Fatalf("failed review must return directly: calls=%d detail=%+v err=%v", calls, got, err)
	}
	body := lastDesktopComment(got)
	refs := regexp.MustCompile(`/api/v1/attachments/([0-9a-f]{32})`).FindAllStringSubmatch(body, -1)
	if len(refs) != 8 || !strings.Contains(body, "`/word/media/image.png`") || strings.Contains(body, "slate-upload:") {
		t.Fatalf("review evidence lost: %q", body)
	}
	for _, ref := range refs {
		item, data, err := core.GetAttachment(t.Context(), ref[1])
		if err != nil || item.BoardID != board.ID || !bytes.Equal(data, png) {
			t.Fatalf("invalid persisted attachment: %v", err)
		}
	}
}

// A real, decodable image resembling a tiny UI screenshot, without user data.
func syntheticReviewPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{248, 250, 252, 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, 0, 640, 42), image.NewUniform(color.RGBA{30, 41, 59, 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(20, 62, 620, 340), image.NewUniform(color.RGBA{226, 232, 240, 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(55, 100, 585, 135), image.NewUniform(color.RGBA{239, 68, 68, 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(55, 165, 380, 180), image.NewUniform(color.RGBA{71, 85, 105, 255}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(buf.Bytes()))
	if err != nil || decoded.Bounds() != img.Bounds() {
		t.Fatalf("invalid screenshot: %v", err)
	}
	return buf.Bytes()
}

func TestReviewScreenshotFailureAndApprovalGate(t *testing.T) {
	for _, scenario := range []string{"failed-missing", "failed-unsafe", "passed-valid", "passed-missing"} {
		t.Run(scenario, func(t *testing.T) {
			core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(blobfs.New(t.TempDir()), blobfs.New(t.TempDir())))
			card, source := newMergeTestCard(t, core, human, board, flow)
			mergeTestCommit(t, source, "feature.txt", "implementation\n")
			mainBefore := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
			calls := 0
			shot := syntheticReviewPNG(t)
			run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, _, prompt string, _ bool, session dispatchSession) (dispatchReply, error) {
				calls++
				if err := session.rememberThread(continueThread); err != nil {
					t.Fatal(err)
				}
				match := regexp.MustCompile(`directly in ("[^"]+")`).FindStringSubmatch(prompt)
				if len(match) != 2 {
					t.Fatal("staging missing")
				}
				staging, _ := strconv.Unquote(match[1])
				if calls > 1 {
					if !session.mustResume || !strings.Contains(prompt, "Reason: ") || !strings.Contains(prompt, "Staged screenshot is missing") || strings.Contains(prompt, "private-missing.png") {
						t.Fatalf("unsafe or unclear screenshot correction prompt: %s", prompt)
					}
				}
				if err := os.WriteFile(filepath.Join(staging, "valid.png"), shot, 0600); err != nil {
					t.Fatal(err)
				}
				reply := dispatchReply{Outcome: "failed", Summary: "- [ ] Independent fixture assertion failed; expected text was absent.\nSlate return: defect\n![valid](slate-upload:valid.png)\n![missing](slate-upload:private-missing.png)"}
				if strings.HasPrefix(scenario, "passed") {
					reply.Outcome = "passed"
					reply.Summary = "Independent fixture checks passed.\n<!-- slate-delivery:preview -->\n运行截图\n![valid](slate-upload:valid.png)"
					reply.Items = "Regression N/A: text fixture only"
					if scenario == "passed-missing" {
						reply.Summary += "\n![missing](slate-upload:private-missing.png)"
					}
				}
				if scenario == "failed-unsafe" {
					reply.Summary += "\n![unsafe](file:///private/sensitive.png)"
				}
				return reply, nil
			}}
			job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
			err := run.handle(t.Context(), job, nil)
			got, getErr := core.GetCardDetail(t.Context(), card.ID)
			if getErr != nil {
				t.Fatal(getErr)
			}
			head := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
			var body string
			for _, comment := range got.Comments {
				body += comment.Body + "\n"
			}
			switch scenario {
			case "failed-missing":
				if err != nil || calls != 1 || got.ColumnID != flow.dev || got.Done || head != mainBefore || !strings.Contains(body, "Independent fixture assertion failed") || !strings.Contains(body, "Screenshot evidence incomplete") || !strings.Contains(body, "Staged screenshot is missing") || strings.Contains(body, "private-missing.png") {
					t.Fatalf("safe failed proof not retained: err=%v calls=%d body=%s", err, calls, body)
				}
			case "passed-valid":
				if err != nil || calls != 1 || !got.Done || !got.PendingAcceptance || head == mainBefore {
					t.Fatalf("valid screenshot approval failed: %v calls=%d", err, calls)
				}
			default:
				if !errors.Is(err, errUnconfirmedRun) || calls != 1+dispatchScreenshotCorrections || got.Done || got.PendingAcceptance || got.ColumnID != flow.review || got.ClaimActive || head != mainBefore || !strings.Contains(body, "Staged screenshot is missing") || strings.Contains(body, "private-missing.png") || strings.Contains(body, "/private/sensitive.png") {
					t.Fatalf("unsafe receipt passed or reason lost: err=%v calls=%d body=%s", err, calls, body)
				}
			}
			if scenario == "failed-missing" || scenario == "passed-valid" {
				refs := regexp.MustCompile(`/api/v1/attachments/([0-9a-f]{32})`).FindAllStringSubmatch(body, -1)
				if len(refs) == 0 {
					t.Fatal("valid screenshot not attached")
				}
				item, data, err := core.GetAttachment(t.Context(), refs[0][1])
				if err != nil || item.BoardID != board.ID || !bytes.Equal(data, shot) {
					t.Fatalf("screenshot attachment not bound: %v", err)
				}
			}
		})
	}
}

func TestDispatchScreenshotExhaustionRetainsPrivateEvidence(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(blobfs.New(t.TempDir()), blobfs.New(t.TempDir())))
	card, err := core.CreateCard(ctx, human, board.ID, kanban.CreateCardInput{Title: "Screenshots", ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: core, sessions: t.TempDir(), text: func() desktopText { return desktopTexts["zh-CN"] }}
	attempts := 0
	var staging string
	run.host = func(_ context.Context, _ dispatchProfile, dir, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
		}
		attempts++
		if attempts == 1 {
			match := regexp.MustCompile(`directly in ("[^"]+")`).FindStringSubmatch(prompt)
			if len(match) != 2 {
				t.Fatal("missing staging directory")
			}
			staging, _ = strconv.Unquote(match[1])
			if err := os.WriteFile(filepath.Join(staging, "proof.png"), syntheticReviewPNG(t), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "done.txt"), []byte("done"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dispatchReply{Outcome: outcomeReady, Summary: "![missing](slate-upload:missing.png)", Items: "- [x] Done"}, nil
	}
	job := dispatchJob{id: card.ID, boardID: board.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err := run.handle(ctx, job, nil); err == nil {
		t.Fatal("unaccepted screenshots caused handoff")
	}
	got, err := core.GetCardDetail(ctx, card.ID)
	if err != nil || got.ColumnID != flow.dev || got.Done || got.ClaimActive || attempts != 1+dispatchScreenshotCorrections {
		t.Fatalf("incorrect exhausted state: %v attempts=%d card=%+v", err, attempts, got)
	}
	checkpoints, err := filepath.Glob(filepath.Join(run.sessions, "*", "*", "development", "codex", "unaccepted-receipt-*"))
	if err != nil || len(checkpoints) != 1 {
		t.Fatalf("missing private checkpoint: %v %v", checkpoints, err)
	}
	if b, err := os.ReadFile(filepath.Join(checkpoints[0], "screenshots", "proof.png")); err != nil || !bytes.Equal(b, syntheticReviewPNG(t)) {
		t.Fatalf("lost screenshot: %v", err)
	}
	if _, err := os.Stat(filepath.Join(checkpoints[0], "UNACCEPTED")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatal("temporary staging should still be removed")
	}
}

func TestDesktopAutoVisualSourceDoesNotRequireScreenshot(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, err := core.CreateCard(t.Context(), human, board.ID, kanban.CreateCardInput{Title: "UI 页面按钮", Description: "Figma 原型：https://figma.com/design/test", EvidenceType: "auto", Tags: []string{"前端"}, ColumnID: flow.dev})
	if err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, profile dispatchProfile, dir, _ string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
		if readOnly {
			return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
		}
		if profile.Host == "codex" {
			if err := os.WriteFile(filepath.Join(dir, "View.tsx"), []byte("export const View=()=>null;\n"), 0600); err != nil {
				return dispatchReply{}, err
			}
			return dispatchReply{Outcome: outcomeReady, Summary: "<!-- slate-delivery:result -->\nUI 页面按钮\n<!-- slate-delivery:preview -->\n未提供运行截图", Items: "- [x] fixture"}, nil
		}
		return dispatchReply{Outcome: "passed", Summary: "Independent fixture checks", Items: "Regression N/A: synthetic fixture"}, nil
	}}
	dev := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	if err = run.handle(t.Context(), dev, nil); err != nil {
		t.Fatal(err)
	}
	got, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil || got.ColumnID != flow.review {
		t.Fatalf("auto did not reach review: %+v %v", got, err)
	}
	review := dispatchJob{id: card.ID, engineer: *board.Engineers[2], profile: testDispatchProfile("pi"), flow: flow, project: board.ProjectPath, review: true}
	if err = run.handle(t.Context(), review, nil); err != nil {
		t.Fatal(err)
	}
	got, err = core.GetCardDetail(t.Context(), card.ID)
	if err != nil || !got.PendingAcceptance {
		t.Fatalf("auto did not reach delivery: %+v %v", got, err)
	}
}

func TestRuntimeScreenshotQualityAdvisory(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(blobfs.New(t.TempDir()), blobfs.New(t.TempDir())))
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Runtime screenshot", EvidenceType: "ui", ColumnID: flow.dev})
	detail, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	job := dispatchJob{id: card.ID, boardID: board.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	for _, prompt := range []string{dispatchPrompt(job, detail, "", "en", true), typedScreenshotCorrectionPrompt("too large", t.TempDir(), false)} {
		if !strings.Contains(prompt, "lossless WebP") || !strings.Contains(prompt, "deviceScaleFactor 2") || !strings.Contains(prompt, "PNG is fine") || !strings.Contains(strings.ToLower(prompt), "crop irrelevant") || !strings.Contains(prompt, "1440×900/920") || !strings.Contains(prompt, "necessary context") || !strings.Contains(prompt, "5 MiB") {
			t.Fatal("missing screenshot quality guidance")
		}
	}
	// Backend tasks do not receive redundant acquisition guidance; no new gate.
	detail.EvidenceType = "backend"
	if strings.Contains(dispatchPrompt(job, detail, "", "en", true), kanban.ScreenshotQualityHint) {
		t.Fatal("unnecessary backend screenshot prompt")
	}
	data, err := base64.StdEncoding.DecodeString("UklGRkAAAABXRUJQVlA4TDMAAAAvC8ABAM1lRP9jF1Hw/gcIs41qMn/Rex3ATBAEgsBssugmMY0QBJM01XYMtxqfaJW9nAAA")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "shot.webp"), data, 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	d := dispatchRun{core: core}
	reply := dispatchReply{Summary: "![current](slate-upload:shot.webp)"}
	if err = d.uploadScreenshots(t.Context(), job, root, &reply); err != nil {
		t.Fatal(err)
	}
	item, body, err := core.GetAttachment(t.Context(), reply.uploadedScreenshotTokens[0])
	if err != nil || item.ContentType != "image/webp" || !bytes.Equal(body, data) {
		t.Fatal("desktop did not preserve WebP", err)
	}
}
