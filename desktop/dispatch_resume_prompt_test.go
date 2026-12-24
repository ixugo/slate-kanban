package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestRoleResumePromptOnlyChangedDataAndSafeFullFallback(t *testing.T) {
	job, card, _, _ := promptCacheFixture()
	job.profile = dispatchProfile{Host: "codex", Model: "fixture", Effort: "high"}
	card.ColumnInstruction = "authoritative column"
	card.Branch = "slate/task"
	card.TargetBranch = "main"
	card.Version = 3
	card.Comments = []*kanban.Comment{{ID: 1, Body: "previous unchanged comment", AuthorKind: "agent"}, {ID: 2, Body: "superseded comment", AuthorKind: "agent"}}
	session := dispatchSession{dir: t.TempDir(), structuredReceipt: true}
	if err := session.rememberThread("01a2a8a1-9f80-7a32-ae49-8626a009fcf9"); err != nil {
		t.Fatal(err)
	}
	build := func(related string) (string, dispatchPromptAnchor) {
		full := dispatchPrompt(job, card, related, "English", true) + "\nCURRENT REFS"
		return prepareRoleResumePrompt(&session, job, card, job.profile, "/isolated/task", "head-sha", full, related, "\nCURRENT REFS")
	}
	first, a := build("[]")
	if !strings.Contains(first, "A private synthetic task") || a.Contract == "" {
		t.Fatal("initial full requirement missing")
	}
	session.savePromptAnchor(a, "codex")
	card.Version = 7
	card.Description += "\n\n<!-- slate-delivered-task-items:start -->\n- [x] completed\n<!-- slate-delivered-task-items:end -->"
	card.Comments = []*kanban.Comment{card.Comments[0], {ID: 3, Body: "fresh blocker", AuthorKind: "human"}}
	second, b := build("[]")
	if len(second) >= len(first) || !strings.Contains(second, "same-role resumed") || !strings.Contains(second, "fresh blocker") || !strings.Contains(second, "comments_removed_ids\":[2]") || !strings.Contains(second, "CURRENT REFS") || !strings.Contains(second, "claim version 7") || strings.Contains(second, "previous unchanged comment") || strings.Contains(second, "A private synthetic task") || !strings.Contains(session.taskContext, "A private synthetic task") {
		t.Fatalf("incorrect delta len=%d vs %d: %s", len(second), len(first), second)
	}
	session.savePromptAnchor(b, "codex")
	if !session.mustResume || session.expectedNative == "" {
		t.Fatal("delta may silently start a new conversation")
	}
	checkFull := func(label string) {
		t.Helper()
		p, _ := build("[]")
		if !strings.Contains(p, "A private synthetic task") {
			t.Fatalf("%s didn't reload full", label)
		}
	}
	originalProfile := job.profile
	job.profile.Model = "new-model"
	checkFull("model")
	job.profile = originalProfile
	originalName := job.engineer.Name
	job.engineer.Name = "next-engineer"
	checkFull("engineer")
	job.engineer.Name = originalName
	originalColumn := card.ColumnInstruction
	card.ColumnInstruction = "changed instruction"
	checkFull("column")
	card.ColumnInstruction = originalColumn
	originalDesc := card.Description
	card.Description = "A private synthetic task changed"
	checkFull("requirements")
	card.Description = originalDesc
	session.promptCompacted.Store(true)
	session.savePromptAnchor(b, "codex")
	checkFull("native compaction")
	session.invalidatePromptAnchor()
	checkFull("unconfirmed context")
	if session.mustResume {
		t.Fatal("full prompt must not require nonexistent prior session")
	}
	session.savePromptAnchor(b, "codex")
	if err := os.WriteFile(filepath.Join(session.dir, "thread-id"), []byte("01a2a8a3-1e8a-7470-9a82-81bf61cf2151"), 0600); err != nil {
		t.Fatal(err)
	}
	checkFull("different native identity")
}

func TestDispatchCompactionObserverRecognizesOnlyStructuredBoundary(t *testing.T) {
	var flag atomic.Bool
	o := dispatchCompactionObserver{flag: &flag}
	o.Write([]byte(`{"type":"message","text":"context_compacted"}` + "\n"))
	if flag.Load() {
		t.Fatal("untrusted text recognized as boundary")
	}
	o.Write([]byte(`{"type":"item.completed","item":{"type":"context_compa`))
	o.Write([]byte(`ction"}}` + "\n"))
	if !flag.Load() {
		t.Fatal("actual native event ignored")
	}
}

func TestRoleResumePromptObservedReplay(t *testing.T) {
	dir := os.Getenv("SLATE_PROMPT_REPLAY_DIR")
	if dir == "" {
		t.Skip("no authorized isolated capture")
	}
	for _, role := range []string{"dev", "review"} {
		files, err := filepath.Glob(filepath.Join(dir, role+"-prompt-*.txt"))
		if err != nil || len(files) != 2 {
			t.Fatal(role, files, err)
		}
		slices.SortFunc(files, func(a, b string) int {
			ia, _ := os.Stat(a)
			ib, _ := os.Stat(b)
			return ia.ModTime().Compare(ib.ModTime())
		})
		session := dispatchSession{dir: t.TempDir(), structuredReceipt: true}
		if err = session.rememberThread("01a2a8a1-9f80-7a32-ae49-8626a009fcf9"); err != nil {
			t.Fatal(err)
		}
		job := dispatchJob{review: role == "review", project: "isolated-project", profile: dispatchProfile{Host: "codex", Model: "gpt-6.1-terra", Effort: "medium"}}
		for i, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			full := string(raw)
			_, data, ok := strings.Cut(full, "Card data: ")
			if !ok {
				t.Fatal("no captured card data")
			}
			dec := json.NewDecoder(strings.NewReader(data))
			var v struct {
				historyCard
				ColumnInstruction string `json:"column_instruction"`
				TargetBranch      string `json:"target_branch"`
				BaseSHA           string `json:"base_sha"`
				EvidenceType      string `json:"evidence_type"`
			}
			if err = dec.Decode(&v); err != nil {
				t.Fatal(err)
			}
			card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{ID: v.ID, Key: v.Key, Title: v.Title, Description: v.Description, Branch: v.Branch, TargetBranch: v.TargetBranch, BaseSHA: v.BaseSHA, EvidenceType: v.EvidenceType, Version: int64(i + 1)}, Tags: v.Tags, Column: v.Column}, ColumnInstruction: v.ColumnInstruction}
			for _, c := range v.Comments {
				card.Comments = append(card.Comments, &kanban.Comment{ID: c.ID, Body: c.Body, Author: c.Author, AuthorKind: c.AuthorKind, CreatedAt: c.CreatedAt})
			}
			p, a := prepareRoleResumePrompt(&session, job, card, job.profile, "isolated-task", v.BaseSHA, full, "[]", data[dec.InputOffset():])
			if i == 0 {
				session.savePromptAnchor(a, "codex")
			} else {
				if !strings.Contains(p, "same-role resumed") {
					t.Fatalf("%s captured context fell back unexpectedly", role)
				}
				t.Logf("%s observed resume prompt: %d bytes -> %d bytes", role, len(raw), len(p))
			}
		}
	}
}
