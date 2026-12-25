package desktop

import (
	"crypto/sha256"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

func promptCacheFixture() (dispatchJob, *kanban.CardDetail, dispatchJob, *kanban.CardDetail) {
	a := dispatchJob{engineer: kanban.Engineer{Name: "Atlas", Prompt: "Use project tests."}, project: "/workspace/project-a", projectDescription: "Owner guidance for A"}
	b := dispatchJob{engineer: kanban.Engineer{Name: "Orion", Prompt: "Use project tests."}, project: "/workspace/project-b", projectDescription: "Owner guidance for B"}
	cardA := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{ID: 1, Key: "A-1", Title: "First feature", Description: "A private synthetic task"}}, Comments: []*kanban.Comment{{ID: 1, Body: "A synthetic comment"}}}
	cardB := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{ID: 2, Key: "B-2", Title: "Second feature", Description: "B private synthetic task"}}, Comments: []*kanban.Comment{{ID: 2, Body: "B synthetic comment"}}}
	return a, cardA, b, cardB
}
func commonPromptBytes(a, b string) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func TestDispatchPromptStablePrefixAndShortRetries(t *testing.T) {
	a, ca, b, cb := promptCacheFixture()
	makePrompt := func(job dispatchJob, card *kanban.CardDetail, lang string, typed bool) string {
		return appendDispatchSessionName(dispatchPrompt(job, card, "[]", lang, typed), card.Key)
	}
	pa, pb := makePrompt(a, ca, "English", true), makePrompt(b, cb, "English", true)
	prefix, tail, ok := strings.Cut(pa, dispatchPromptDataMarker)
	other, otherTail, otherOK := strings.Cut(pb, dispatchPromptDataMarker)
	if !ok || !otherOK || prefix != other || len(prefix) < 1000 {
		t.Fatal("task-independent operating contract is not stable")
	}
	for _, value := range []string{a.engineer.Name, a.project, a.projectDescription, ca.Title, ca.Description, "A synthetic comment"} {
		if strings.Contains(prefix, value) || !strings.Contains(tail, value) || strings.Contains(otherTail, value) {
			t.Fatalf("dynamic data not isolated: %s", value)
		}
	}
	a.review = true
	differentSkill := b
	differentSkill.engineer.Prompt = "Use a different configured test guidance."
	for _, variant := range []string{makePrompt(differentSkill, cb, "English", true), makePrompt(a, ca, "English", true), makePrompt(b, cb, "简体中文", true), makePrompt(b, cb, "English", false)} {
		p, _, _ := strings.Cut(variant, dispatchPromptDataMarker)
		if p == prefix {
			t.Fatal("different role/language/schema/guidance shared prefix")
		}
	}
	// Provider/profile cache identity is external to the text; never share native
	// conversations across tasks just to make cached model requests.
	namespace := func(profile dispatchProfile) [32]byte {
		return sha256.Sum256([]byte(profile.Host + "\x00" + profile.Model + "\x00" + prefix))
	}
	if namespace(dispatchProfile{Host: "codex", Model: "a"}) == namespace(dispatchProfile{Host: "claude", Model: "a"}) || namespace(dispatchProfile{Host: "codex", Model: "a"}) == namespace(dispatchProfile{Host: "codex", Model: "b"}) {
		t.Fatal("cache identity collision")
	}
	correction := typedFormatCorrectionPrompt("field task_items is required", 1, false)
	next := typedContinuationPrompt("Run narrow regression next", "/tmp/slate-shots", 1, false)
	shot := typedScreenshotCorrectionPrompt("invalid filename", "/tmp/slate-shots", true)
	for _, prompt := range []string{correction, next, shot} {
		if strings.Contains(prompt, structuredReceiptPrompt(false)) || len(prompt) > 2000 || !strings.Contains(prompt, "SAME native task session") || !strings.Contains(prompt, "Never invent evidence") {
			t.Fatal("retry repeated full contract or omitted resume guard")
		}
	}
	if strings.Contains(next, "null handoff fields") || !strings.Contains(correction, "field task_items is required") || !strings.Contains(next, "Run narrow regression next") || !strings.Contains(shot, "invalid filename") {
		t.Fatal("retry error/progress lost")
	}
	t.Logf("after: common=%d prefix=%d sha=%x initial_a=%d initial_b=%d correction=%d continuation=%d screenshot=%d", commonPromptBytes(pa, pb), len(prefix), sha256.Sum256([]byte(prefix)), len(pa), len(pb), len(correction), len(next), len(shot))
}

func TestTypedDispatchPromptUsesBatchAndCompactReceipt(t *testing.T) {
	job, card, _, _ := promptCacheFixture()
	for _, review := range []bool{false, true} {
		job.review = review
		prompt := dispatchPrompt(job, card, "[]", "English", true)
		for _, want := range []string{"start_acceptance_batch", "finish_acceptance_batch", "advertised inputSchema", "omit tests", "independent", "actual", "retry_of_run_id", "repair notes only in finish source_body", "never attach unrelated frontend/backend criteria"} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("review=%t missing %q", review, want)
			}
		}
		for _, old := range []string{"put_acceptance_criterion", "record_acceptance_evidence", "JSON schema:", "Slate test: ID FULL_GIT_SHA"} {
			if strings.Contains(prompt, old) {
				t.Fatalf("review=%t duplicated legacy workflow %q", review, old)
			}
		}
		if review && (!strings.Contains(prompt, "result.regression_paths") || !strings.Contains(prompt, "result.regression_exemption") || strings.Contains(prompt, "Regression file: relative/path")) {
			t.Fatal("review must use actual paths without hand classification")
		}
	}
}

func TestDispatchHumanDeliveryGuidanceUsesCommonRolePrompt(t *testing.T) {
	job, card, _, _ := promptCacheFixture()
	job.engineer.Kind = kanban.EngineerBackend
	for _, typed := range []bool{true, false} {
		prompt := dispatchPrompt(job, card, "[]", "简体中文", typed)
		for _, want := range []string{"新增什么", "旧逻辑→新逻辑", "影响范围", "请求参数、响应参数及改动字段", "缺失不阻交付"} {
			if strings.Count(prompt, want) != 1 {
				t.Fatalf("typed=%v expected exactly one shared delivery guidance %q", typed, want)
			}
		}
	}
}
