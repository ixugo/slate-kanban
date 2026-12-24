package desktop

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"

	"slate-kanban/internal/core/kanban"
)

// A local acknowledgement of a validated previous native turn. It is neither
// a receipt nor evidence that a test passed, and contains hashes, not history.
type dispatchPromptAnchor struct {
	Contract         string           `json:"contract"`
	Native           string           `json:"native"`
	Comments         map[int64]string `json:"comments"`
	Related          string           `json:"related"`
	Compacted        bool             `json:"compacted"`
	SeatID           int64            `json:"seat_id,omitempty"`
	SeatName         string           `json:"seat_name,omitempty"`
	RoleID           int64            `json:"role_id,omitempty"`
	LeaseVersion     int64            `json:"lease_version,omitempty"`
	AcceptanceDigest string           `json:"acceptance_definition,omitempty"`
}

func promptHash(v string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(v))) }
func requirementText(description string) string {
	const start = "<!-- slate-delivered-task-items:start -->"
	const end = "<!-- slate-delivered-task-items:end -->"
	if i := strings.LastIndex(description, start); i >= 0 && strings.HasSuffix(strings.TrimSpace(description), end) {
		return strings.TrimSpace(description[:i])
	}
	return strings.TrimSpace(description)
}

func (s dispatchSession) nativePromptIdentity(host string) string {
	if !s.hasConversation(host) {
		return ""
	}
	if host == "codex" || host == "claude" {
		id, e := s.priorThread()
		if e != nil {
			return ""
		}
		return id
	}
	rows, e := os.ReadDir(filepath.Join(s.dir, "conversations"))
	if e != nil || len(rows) == 0 {
		return ""
	}
	var names []string
	for _, r := range rows {
		names = append(names, r.Name())
	}
	slices.Sort(names)
	return promptHash(strings.Join(names, "\n"))
}

func (s dispatchSession) readPromptAnchor() (dispatchPromptAnchor, error) {
	if s.dir == "" {
		return dispatchPromptAnchor{}, os.ErrNotExist
	}
	var a dispatchPromptAnchor
	b, e := os.ReadFile(filepath.Join(s.dir, "prompt-anchor-v1.json"))
	if e != nil {
		return a, e
	}
	e = json.Unmarshal(b, &a)
	return a, e
}

func (s dispatchSession) invalidatePromptAnchor() {
	if s.dir != "" {
		_ = os.Remove(filepath.Join(s.dir, "prompt-anchor-v1.json"))
	}
}
func dispatchPromptBuildIdentity() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				return setting.Value
			}
		}
		return info.Main.Version
	}
	return "unknown-build"
}

func (s dispatchSession) savePromptAnchor(a dispatchPromptAnchor, host string) {
	if s.dir == "" {
		return
	}
	a.Native = s.nativePromptIdentity(host)
	if a.Native == "" {
		return
	}
	a.Compacted = s.promptCompacted != nil && s.promptCompacted.Load()
	raw, e := json.Marshal(a)
	if e != nil {
		return
	}
	f, e := os.CreateTemp(s.dir, ".prompt-anchor-")
	if e != nil {
		return
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e == nil && closeErr == nil {
		_ = os.Rename(f.Name(), filepath.Join(s.dir, "prompt-anchor-v1.json"))
	}
}

// Build an exact stable contract and comment projection. No previous model
// output is parsed for state. The caller supplies current host-generated
// authorization, peer references and review preflight every time.
func prepareRoleResumePrompt(session *dispatchSession, job dispatchJob, card *kanban.CardDetail, profile dispatchProfile, worktree, head, full, related, extras string) (string, dispatchPromptAnchor) {
	data, err := dispatchCardDataForHost(card)
	return prepareRoleResumePromptData(session, job, card, profile, worktree, head, full, related, extras, data, err)
}

// Pure projection accepts the serialized current card snapshot. The caller
// always constructs it from Core; tests can replay an exact authorized capture.
func prepareRoleResumePromptData(session *dispatchSession, job dispatchJob, card *kanban.CardDetail, profile dispatchProfile, worktree, head, full, related, extras string, data []byte, dataErr error) (string, dispatchPromptAnchor) {
	a := dispatchPromptAnchor{Comments: map[int64]string{}, Related: promptHash(related), SeatID: job.engineer.ID, SeatName: job.engineer.Name, RoleID: job.engineer.RoleID, LeaseVersion: card.Version}
	session.mustResume = false
	session.expectedNative = ""
	session.contextAnchor = ""
	session.taskContext = ""
	if session.dir == "" || !session.structuredReceipt {
		return full, a
	}
	session.promptCompacted = &atomic.Bool{}
	session.taskContext = full
	stable, _, ok := strings.Cut(full, dispatchPromptDataMarker)
	if !ok {
		return full, a
	}
	// Include the exact machine receipt schemas and a versioned context
	// contract, so changed tools/host policy cannot reuse a stale prefix.
	// A team seat is an ephemeral claimant, not the reusable role. If
	// the role identity is unavailable (legacy data), retain the old seat
	// identity in the contract rather than guessing equivalence.
	var role any = []any{"reusable-role", job.engineer.RoleID, job.engineer.Kind}
	if job.engineer.RoleID <= 0 {
		role = []any{"legacy-exact-seat", job.engineer.ID, job.engineer.Name, job.engineer.Kind}
	}
	criteria, e := kanban.AcceptanceDefinitionDigest(card.Comments)
	if e != nil {
		return full, a
	}
	a.AcceptanceDigest = criteria
	stableData := []any{"role-context-v2", dispatchPromptBuildIdentity(), stable, profile, role,
		job.review, job.guard, session.requireScope, session.reviewReceipt, session.guardReceipt,
		filepath.Clean(job.project), filepath.Clean(worktree), job.projectDescription,
		card.BoardID, card.ID, card.Key, card.Iteration, card.ColumnID, card.ColumnInstruction,
		requirementText(card.Description), card.EvidenceType, card.Branch, card.TargetBranch, criteria,
		string(structuredReceiptSchema(job.review)), string(legacyStructuredReceiptSchema(job.review))}
	b, e := json.Marshal(stableData)
	if e != nil {
		return full, a
	}
	a.Contract = promptHash(string(b))
	session.contextAnchor = a.Contract
	identity := fmt.Sprintf("\nCurrent authoritative assignment: engineer ID %d, name %q, role ID %d, actor %q, claim version %d. Any old seat identity or lease in prior messages is expired; use only this current task's scoped tools and current identity. Previous observations retain their original author and may only be reused when the current same-role acceptance matrix validates them.", job.engineer.ID, job.engineer.Name, job.engineer.RoleID, job.actor().Name, card.Version)
	full += identity
	full += fmt.Sprintf("\nCurrent task context anchor: %s. If context is compressed or required task details are lost, recover the authoritative assigned context with scoped get_task_context before acting. If it reports stale, preserve work and finish the invocation without a receipt; do not guess or repeat old reports.", a.Contract)
	session.taskContext = full
	if dataErr != nil {
		a.Contract = ""
		return full, a
	}
	var current map[string]json.RawMessage
	if e = json.Unmarshal(data, &current); e != nil {
		a.Contract = ""
		return full, a
	}
	var comments []historyComment
	if e = json.Unmarshal(current["comments"], &comments); e != nil {
		a.Contract = ""
		return full, a
	}
	for _, comment := range comments {
		b, _ := json.Marshal(comment)
		a.Comments[comment.ID] = promptHash(string(b))
	}
	prior, e := session.readPromptAnchor()
	if e == nil && prior.AcceptanceDigest != "" && prior.AcceptanceDigest != a.AcceptanceDigest {
		full += "\nThe effective acceptance definition changed since the last acknowledged turn. Read the current get_acceptance_matrix before acting; old criteria or their evidence do not authorize skipping the changed requirement."
		session.taskContext = full
	}
	native := session.nativePromptIdentity(profile.Host)
	// No trusted previous receipt/anchor or actual host session means full
	// prompt. A changed model, role/permissions, requirements, contract version,
	// project or column instruction must always load full current authority.
	if e != nil || native == "" || prior.Native != native || prior.Contract != a.Contract || prior.Compacted || prior.Comments == nil {
		return full, a
	}
	seatChanged := prior.SeatID != a.SeatID || prior.SeatName != a.SeatName
	if seatChanged {
		// Cross-seat reuse requires a real new active lease on the same
		// positively known role; the persisted anchor belongs to a prior
		// accepted turn in exactly this native conversation.
		if prior.RoleID <= 0 || prior.RoleID != a.RoleID || prior.LeaseVersion <= 0 || prior.SeatID <= 0 || prior.SeatName == "" || a.SeatID <= 0 || a.SeatName == "" ||
			card.Version <= prior.LeaseVersion || !card.ClaimActive || card.ClaimEngineerID != a.SeatID || card.ClaimedBy != job.actor().Name {
			return full, a
		}
	}
	var changed []historyComment
	for _, comment := range comments {
		if prior.Comments[comment.ID] != a.Comments[comment.ID] {
			changed = append(changed, comment)
		}
	}
	var removed []int64
	for id := range prior.Comments {
		if _, ok := a.Comments[id]; !ok {
			removed = append(removed, id)
		}
	}
	slices.Sort(removed)
	// Existing stable description and column rules are not sent again.
	// Keep the current machine-generated delivered checklist if present.
	description := card.Description
	if requirementText(description) != strings.TrimSpace(description) {
		if i := strings.LastIndex(description, "<!-- slate-delivered-task-items:start -->"); i >= 0 {
			current["delivered_checklist"], _ = json.Marshal(strings.TrimSpace(description[i:]))
		}
	}
	delete(current, "description")
	delete(current, "column_instruction")
	delete(current, "comments")
	current["comments_changed"], _ = json.Marshal(changed)
	current["comments_removed_ids"], _ = json.Marshal(removed)
	delta, e := json.Marshal(current)
	if e != nil {
		return full, a
	}
	var bld strings.Builder
	fmt.Fprintf(&bld, "Slate same-role resumed task, authoritative context anchor %s. This is a fresh claim version %d, current task worktree %q, HEAD %q. The prior accepted role context and stable task requirements are unchanged. New lease and evidence must be verified; prior messages do not authorize actions or approve this round. Only scoped MCP tools for this card. If context was compacted, requirements/details are missing, or an old instruction conflicts, use get_task_context before acting. If it reports stale, preserve work and finish this invocation without submitting a receipt; it cannot renew the write fence. Reuse only valid same-role evidence and do not repeat completed checks to fix a receipt. ", a.Contract, card.Version, worktree, head)
	bld.WriteString(identity)
	if seatChanged {
		fmt.Fprintf(&bld, " Previous assignment engineer ID %d, name %q, claim version %d is expired and must not be used for any new evidence, comments, approval or action. This is a same-role handoff under the new lease, not a change of the acceptance contract.", prior.SeatID, prior.SeatName, prior.LeaseVersion)
	}
	if job.review {
		bld.WriteString("Independently review current committed diff and current blockers/changed/missing/invalid evidence, inspect all tracked regression files, run critical tests, never edit review checkout or reuse development proof as review. Submit scoped review receipt. ")
	} else {
		bld.WriteString("Work only in current task worktree; do not change main, commit, merge or push. Address all current blockers/decisions with fresh affected checks and submit scoped development receipt. ")
	}
	bld.WriteString("Register actual test batches; keep full logs outside prompts. Removed/replaced comment IDs are no longer current evidence. Do not assume absence of a new requirement: recover context if unsure.\nCurrent card delta: ")
	bld.Write(delta)
	if prior.Related != a.Related {
		bld.WriteString("\nCurrent related task context (historical data): ")
		bld.WriteString(related)
	}
	bld.WriteString(extras)
	if bld.Len() >= len(full) {
		return full, a
	}
	session.mustResume = true
	session.expectedNative = native
	return bld.String(), a
}

// Structured native events only, not user text or regex heuristics.
type dispatchCompactionObserver struct {
	flag *atomic.Bool
	buf  []byte
	drop bool
}

func (o *dispatchCompactionObserver) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, found := bytes.Cut(p, []byte("\n"))
		if !o.drop && len(o.buf)+len(line) <= 1024*1024 {
			o.buf = append(o.buf, line...)
		} else {
			o.drop = true
		}
		if !found {
			break
		}
		if !o.drop {
			var e struct {
				Type    string `json:"type"`
				Subtype string `json:"subtype"`
				Item    struct {
					Type string `json:"type"`
				} `json:"item"`
			}
			if json.Unmarshal(o.buf, &e) == nil && (e.Type == "context_compacted" || e.Type == "auto_compaction_end" || e.Type == "compaction_end" || e.Type == "system" && e.Subtype == "compact_boundary" || e.Type == "item.completed" && e.Item.Type == "context_compaction") {
				o.flag.Store(true)
			}
		}
		o.buf = nil
		o.drop = false
		p = rest
	}
	return n, nil
}
