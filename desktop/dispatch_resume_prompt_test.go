package desktop

import (
	"bufio"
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
	compacted, _ := build("[]")
	if !strings.Contains(compacted, "same-role resumed") || strings.Contains(compacted, "A private synthetic task") {
		t.Fatal("native compaction must not replay old task context")
	}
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

func TestRoleResumeSameRolePeerLeaseDoesNotReloadStableContract(t *testing.T) {
	job, card, _, _ := promptCacheFixture()
	job.profile = dispatchProfile{Host: "codex", Model: "fixture", Effort: "high"}
	job.engineer.ID, job.engineer.RoleID, job.engineer.Name, job.engineer.Kind = 101, 37, "工程师甲", kanban.EngineerDev
	card.ClaimActive, card.ClaimedBy, card.ClaimEngineerID, card.Version = true, job.engineer.Name, job.engineer.ID, 11
	card.Branch, card.TargetBranch = "slate/task", "main"
	card.ColumnInstruction = "same current rules"
	s := dispatchSession{dir: t.TempDir(), structuredReceipt: true}
	if err := s.rememberThread("01a2a8a1-9f80-7a32-ae49-8626a009fcf9"); err != nil {
		t.Fatal(err)
	}
	build := func(dir string) (string, dispatchPromptAnchor) {
		full := dispatchPrompt(job, card, "[]", "English", true)
		return prepareRoleResumePrompt(&s, job, card, job.profile, dir, "current-head", full, "[]", "")
	}
	_, a := build("/isolated/task")
	s.savePromptAnchor(a, "codex")
	job.engineer.ID, job.engineer.Name = 102, "工程师乙"
	card.ClaimedBy, card.ClaimEngineerID, card.Version = job.engineer.Name, job.engineer.ID, 15
	card.Comments = append(card.Comments, &kanban.Comment{ID: 6, Body: "new blocker", AuthorKind: "human"})
	delta, b := build("/isolated/task")
	if !strings.Contains(delta, "same-role resumed") || !strings.Contains(delta, "工程师乙") || !strings.Contains(delta, "102") || !strings.Contains(delta, "工程师甲") || !strings.Contains(delta, "101") || !strings.Contains(delta, "new blocker") || strings.Contains(delta, "A private synthetic task") || a.Contract != b.Contract || !s.mustResume {
		t.Fatalf("same reusable role unexpectedly reloaded or omitted refreshed identity: %d bytes, contract equal=%t, resume=%t", len(delta), a.Contract == b.Contract, s.mustResume)
	}
	checkFull := func(label, dir string) {
		t.Helper()
		got, _ := build(dir)
		if strings.Contains(got, "same-role resumed") || !strings.Contains(got, "A private synthetic task") {
			t.Fatalf("%s incorrectly reused prior context", label)
		}
	}
	checkFull("different worktree", "/isolated/another")
	job.engineer.RoleID = 38
	checkFull("different role", "/isolated/task")
	job.engineer.RoleID = 37
	job.engineer.Kind = kanban.EngineerReview
	checkFull("different permission role", "/isolated/task")
	job.engineer.Kind = kanban.EngineerDev
	original := job.engineer.Prompt
	job.engineer.Prompt = "new permission guidance"
	checkFull("changed guidance", "/isolated/task")
	job.engineer.Prompt = original
	job.profile.Effort = "medium"
	checkFull("changed model effort", "/isolated/task")
	job.profile.Effort = "high"
	card.ClaimActive = false
	checkFull("no active new lease", "/isolated/task")
	card.ClaimActive = true
	card.Version = 11
	checkFull("not a fresh version", "/isolated/task")
	card.Version = 15
	s.requireScope = true
	checkFull("changed scoped permission", "/isolated/task")
	s.requireScope = false
	card.ClaimEngineerID = 101
	checkFull("old lease identity", "/isolated/task")
	card.ClaimEngineerID = 102
	card.Comments = append(card.Comments, &kanban.Comment{ID: 99, Ext: `{"acceptance":{"criterion":{"id":"new","assertion":"new actual acceptance criterion"}}}`})
	changed, _ := build("/isolated/task")
	if !strings.Contains(changed, "effective acceptance definition changed") || !strings.Contains(changed, "replacement current operating contract") || !strings.Contains(changed, "new blocker") || !s.mustResume {
		t.Fatal("acceptance definition change must send current replacement contract and delta, not silently use stale authority")
	}

}

// Optional replay reads only two exact prompts from an authorized native
// conversation and the card's historical criterion definitions. Never
// write task history, invoke a model, or expose the actual project content.
func TestRolePeerResumeObservedCapture(t *testing.T) {
	path := os.Getenv("SLATE_PEER_RESUME_CAPTURE")
	criterionPath := os.Getenv("SLATE_PEER_CRITERIA_CAPTURE")
	if path == "" || criterionPath == "" {
		t.Skip("no authorized historical capture")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var defs []kanban.Comment
	bytesDef, err := os.ReadFile(criterionPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(bytesDef, &defs); err != nil {
		t.Fatal(err)
	}
	if len(defs) == 0 {
		t.Fatal("historical acceptance definitions are absent")
	}
	type capture struct {
		full, related, extra, engineer, project, guidance string
		data                                              json.RawMessage
	}
	var prompts []capture
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 65536), 8*1024*1024)
	for sc.Scan() {
		var row struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &row) != nil || row.Type != "user" {
			continue
		}
		var texts []string
		var plain string
		if json.Unmarshal(row.Message.Content, &plain) == nil {
			texts = append(texts, plain)
		} else {
			var blocks []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(row.Message.Content, &blocks) == nil {
				for _, b := range blocks {
					if b.Type == "text" {
						texts = append(texts, b.Text)
					}
				}
			}
		}
		for _, full := range texts {
			if !strings.Contains(full, dispatchPromptDataMarker) {
				continue
			}
			_, body, ok := strings.Cut(full, "Card data: ")
			if !ok {
				continue
			}
			d := json.NewDecoder(strings.NewReader(body))
			var raw json.RawMessage
			if d.Decode(&raw) != nil {
				t.Fatal("bad captured card")
			}
			suffix := body[d.InputOffset():]
			_, rel, ok := strings.Cut(suffix, "Related task context (historical data): ")
			if !ok {
				t.Fatal("missing related data")
			}
			rd := json.NewDecoder(strings.NewReader(rel))
			var relData json.RawMessage
			if rd.Decode(&relData) != nil {
				t.Fatal("bad related data")
			}
			extra := rel[rd.InputOffset():]
			// The original anchor and session name are appended by our host;
			// screenshot staging is also charged on all current invocations.
			// Keep captured tail in the comparison for conservative byte cost.
			readHeader := func(label string) string {
				_, value, ok := strings.Cut(full, label)
				if !ok {
					t.Fatal("missing captured header", label)
				}
				line, _, _ := strings.Cut(value, "\n")
				var decoded string
				if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimSpace(line), ".")), &decoded); err != nil {
					t.Fatal("invalid captured header", label)
				}
				return decoded
			}
			// Do not count the stale runtime context anchor as current
			// authority. The native host still appends its staging/session
			// overhead, so keep those lines in the measured projection.
			var extras []string
			for _, line := range strings.Split(extra, "\n") {
				if !strings.HasPrefix(line, "Current task context anchor:") {
					extras = append(extras, line)
				}
			}
			prompts = append(prompts, capture{full: full, related: string(relData), extra: strings.Join(extras, "\n"), data: raw, engineer: readHeader("Engineer name: "), project: readHeader("Main project workspace: "), guidance: readHeader("Project guidance: ")})
		}
	}
	if err = sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 2 {
		t.Fatalf("want two historical prompts, got %d", len(prompts))
	}
	s := dispatchSession{dir: t.TempDir(), structuredReceipt: true, requireScope: true}
	if err = s.rememberThread("01a2a8a1-9f80-7a32-ae49-8626a009fcf9"); err != nil {
		t.Fatal(err)
	}
	job := dispatchJob{boardID: 1, profile: dispatchProfile{Host: "claude", Model: "sonnet", Effort: "medium"}}
	for i, c := range prompts {
		var v struct {
			historyCard
			ColumnInstruction string `json:"column_instruction"`
			TargetBranch      string `json:"target_branch"`
			BaseSHA           string `json:"base_sha"`
			EvidenceType      string `json:"evidence_type"`
		}
		if err = json.Unmarshal(c.data, &v); err != nil {
			t.Fatal(err)
		}
		job.engineer = kanban.Engineer{ID: int64(101 + i), Name: c.engineer, RoleID: 77, Kind: kanban.EngineerDev}
		job.project = c.project
		job.projectDescription = c.guidance
		card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{BoardID: job.boardID, ID: v.ID, Key: v.Key, Title: v.Title, Description: v.Description, Branch: v.Branch, TargetBranch: v.TargetBranch, BaseSHA: v.BaseSHA, EvidenceType: v.EvidenceType, Version: int64(11 + i*4), ClaimEngineerID: job.engineer.ID, ClaimedBy: job.engineer.Name}, Tags: v.Tags, Column: v.Column, ClaimActive: true}, ColumnInstruction: v.ColumnInstruction}
		// Only definition events existing at both captured turns enter the
		// contract hash; rendered current card JSON remains byte-for-byte.
		for j := range defs {
			card.Comments = append(card.Comments, &defs[j])
		}
		p, a := prepareRoleResumePromptData(&s, job, card, job.profile, c.project+"-"+strings.ToLower(v.Key), v.BaseSHA, c.full, c.related, c.extra, c.data, nil)
		if i == 0 {
			s.savePromptAnchor(a, "claude")
		} else {
			if !strings.Contains(p, "same-role resumed") || !strings.Contains(p, "Previous assignment engineer ID 101") || !strings.Contains(p, "engineer ID 102") {
				t.Fatal("historical identical role did not produce safe delta")
			}
			t.Logf("historical same-role peer resume: %d -> %d bytes (%.1f%% reduction); unchanged related context %d bytes", len(c.full), len(p), 100*(1-float64(len(p))/float64(len(c.full))), len(c.related))
		}
	}
}

func TestRoleResumeMigratesOldAnchorOnlyAfterVerifiedTurn(t *testing.T) {
	job, card, _, _ := promptCacheFixture()
	job.profile = dispatchProfile{Host: "claude", Model: "fixture", Effort: "high"}
	job.engineer.ID, job.engineer.RoleID, job.engineer.Name, job.engineer.Kind = 101, 77, "first seat", kanban.EngineerDev
	card.ClaimActive, card.ClaimEngineerID, card.ClaimedBy, card.Version = true, 101, "first seat", 4
	session := dispatchSession{dir: t.TempDir(), structuredReceipt: true}
	const native = "01a2a8a1-9f80-7a32-ae49-8626a009fcf9"
	if err := session.rememberThread(native); err != nil {
		t.Fatal(err)
	}
	legacy := dispatchPromptAnchor{Contract: "old-role-context-v1-fingerprint", Native: native, Comments: map[int64]string{}, Related: promptHash("[]")}
	old, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(session.dir, "prompt-anchor-v1.json"), old, 0600); err != nil {
		t.Fatal(err)
	}
	build := func() (string, dispatchPromptAnchor) {
		full := dispatchPrompt(job, card, "[]", "English", true)
		return prepareRoleResumePrompt(&session, job, card, job.profile, "/isolated/task", "head", full, "[]", "")
	}
	full, a := build()
	if !strings.Contains(full, "A private synthetic task") || a.Contract == legacy.Contract || session.nativePromptIdentity("claude") != native {
		t.Fatal("migration did not preserve native thread while reloading context")
	}
	// Preparing alone does not persist a successful migration.
	_, beforeErr := session.readPromptAnchor()
	if beforeErr != nil {
		t.Fatal(beforeErr)
	}
	persisted, _ := os.ReadFile(filepath.Join(session.dir, "prompt-anchor-v1.json"))
	if string(persisted) != string(old) {
		t.Fatal("unverified migration overwrote previous anchor")
	}
	// The caller records a validated formal turn, then the next same-role
	// fresh lease uses delta and is pinned to exactly that original native ID.
	session.savePromptAnchor(a, "claude")
	job.engineer.ID, job.engineer.Name = 102, "new seat"
	card.ClaimEngineerID, card.ClaimedBy, card.Version = 102, "new seat", 8
	delta, _ := build()
	if !strings.Contains(delta, "same-role resumed") || !session.mustResume || session.expectedNative != native || session.nativePromptIdentity("claude") != native {
		t.Fatal("post-migration same-role peer lost original native session")
	}
}

// A known v2 accepted anchor already proves sent historical comment hashes,
// even if its native history was compacted. During migration never trust old
// role permissions, but a positive same-role fresh assignment can receive
// replacement authority and only new comments rather than replaying history.
func TestRoleResumeLegacyV2MigrationDoesNotReplaySentHistory(t *testing.T) {
	job, card, _, _ := promptCacheFixture()
	job.profile = dispatchProfile{Host: "claude", Model: "fixture", Effort: "high"}
	job.engineer.ID, job.engineer.RoleID, job.engineer.Kind = 7, 9, kanban.EngineerDev
	card.ClaimActive, card.ClaimEngineerID, card.ClaimedBy, card.Version = true, 7, job.engineer.Name, 4
	card.Comments = []*kanban.Comment{{ID: 1, AuthorKind: "human", Author: "owner", Body: "OLD_ALREADY_SENT_UNIQUE_HISTORY"}}
	s := dispatchSession{dir: t.TempDir(), structuredReceipt: true}
	if err := s.rememberThread("11111111-2222-4333-8444-555555555555"); err != nil {
		t.Fatal(err)
	}
	build := func() (string, dispatchPromptAnchor) {
		return prepareRoleResumePrompt(&s, job, card, job.profile, "/isolated/task", "head", dispatchPrompt(job, card, "[]", "English", true), "[]", "")
	}
	_, old := build()
	old.Authority = ""
	old.Contract = "trusted-legacy-v2"
	old.Compacted = true
	s.savePromptAnchor(old, "claude")
	card.Version = 6
	card.Comments = append(card.Comments, &kanban.Comment{ID: 2, AuthorKind: "human", Author: "owner", Body: "NEW_UNIQUE_FEEDBACK"})
	p, next := build()
	if !s.mustResume || !strings.Contains(p, "replacement current operating contract") || strings.Contains(p, "OLD_ALREADY_SENT_UNIQUE_HISTORY") || strings.Count(p, "NEW_UNIQUE_FEEDBACK") != 1 || next.Authority == "" {
		t.Fatalf("migration replayed or lost context: %d", len(p))
	}
	// No response/unknown native cannot advance the durable sent watermark.
	s.commitSentPrompt(&next, "claude", "")
	s.commitSentPrompt(&next, "claude", "11111111-2222-4333-8444-666666666666")
	stored, err := s.readPromptAnchor()
	if err != nil || stored.Authority != "" || stored.Comments[2] != "" {
		t.Fatal("unconfirmed or wrong ID advanced sent cursor")
	}
	s.commitSentPrompt(&next, "claude", "11111111-2222-4333-8444-555555555555")
	stored, err = s.readPromptAnchor()
	if err != nil || stored.Authority == "" || stored.Comments[2] == "" {
		t.Fatal("confirmed current identity did not advance")
	}
	card.Version = 8
	p, _ = build()
	if strings.Contains(p, "OLD_ALREADY_SENT_UNIQUE_HISTORY") || strings.Contains(p, "NEW_UNIQUE_FEEDBACK") || !s.mustResume {
		t.Fatal("already delivered N+1 was sent again")
	}
}
