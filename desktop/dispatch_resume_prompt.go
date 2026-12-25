package desktop

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"slate-kanban/internal/core/kanban"
)

// A local acknowledgement of a genuinely delivered native task message. It is neither
// a receipt nor evidence that a test passed, and contains hashes, not history.
type dispatchPromptAnchor struct {
	Contract         string           `json:"contract"`
	Authority        string           `json:"authority,omitempty"`
	Native           string           `json:"native"`
	Comments         map[int64]string `json:"comments"`
	Related          string           `json:"related"`
	Compacted        bool             `json:"compacted"`
	SeatID           int64            `json:"seat_id,omitempty"`
	SeatName         string           `json:"seat_name,omitempty"`
	RoleID           int64            `json:"role_id,omitempty"`
	LeaseVersion     int64            `json:"lease_version,omitempty"`
	AcceptanceDigest string           `json:"acceptance_definition,omitempty"`
	PiFile           string           `json:"pi_file,omitempty"`
	PiOffset         int64            `json:"pi_offset,omitempty"`
	PiBoundary       string           `json:"pi_boundary,omitempty"`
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
	if row, ok := singlePiConversation(s.dir); ok {
		return row.id
	}
	return ""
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
func (s dispatchSession) savePromptAnchor(a dispatchPromptAnchor, host string) bool {
	if s.dir == "" {
		return false
	}
	native := s.nativePromptIdentity(host)
	if a.Native != "" && a.Native != native {
		return false
	}
	a.Native = native
	if a.Native == "" {
		return false
	}
	a.Compacted = s.promptCompacted != nil && s.promptCompacted.Load()
	if host == "pi" || host == "on-my-pi" {
		c, ok := singlePiConversation(s.dir)
		if !ok || c.id != native {
			return false
		}
		a.PiFile, a.PiOffset, a.PiBoundary = filepath.Base(c.file), c.offset, c.boundaryDigest(c.offset)
		if a.PiBoundary == "" {
			return false
		}
	}
	raw, e := json.Marshal(a)
	if e != nil {
		return false
	}
	f, e := os.CreateTemp(s.dir, ".prompt-anchor-")
	if e != nil {
		return false
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e == nil && closeErr == nil {
		return os.Rename(f.Name(), filepath.Join(s.dir, "prompt-anchor-v1.json")) == nil
	}
	return false
}

// commitSentPrompt advances only a message's actual native delivery, not the
// pending receipt or approval. A mismatching, absent or unknown ID is not
// allowed to overwrite a previously confirmed baseline.
func (s dispatchSession) commitSentPrompt(a *dispatchPromptAnchor, host, native string) bool {
	if a == nil || a.Contract == "" || native == "" || s.nativePromptIdentity(host) != native {
		return false
	}
	confirmed := *a
	confirmed.Native = native
	return s.savePromptAnchor(confirmed, host)
}

// The bounded feedback-recheck prompt sends only the explicitly appended
// comments, not a fresh entire card projection. Preserve the previously sent
// hashes and advance exactly those new observations if the contract matches.
func (s dispatchSession) feedbackSentAnchor(job dispatchJob, card *kanban.CardDetail, host, contract string, added []*kanban.Comment) *dispatchPromptAnchor {
	a, err := s.readPromptAnchor()
	if err != nil || a.Native == "" || a.Native != s.nativePromptIdentity(host) || contract == "" || a.Contract != contract || a.Comments == nil {
		return nil
	}
	a.SeatID, a.SeatName, a.RoleID, a.LeaseVersion = job.engineer.ID, job.engineer.Name, job.engineer.RoleID, card.Version
	for _, c := range historyCardOf(card.CardView, added).Comments {
		b, _ := json.Marshal(c)
		a.Comments[c.ID] = promptHash(string(b))
	}
	return &a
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
	// The authority namespace changes on actual role/permission/tool
	// contract changes, not merely a build number. Same-role requirements
	// can evolve: send the replacement instructions plus new feedback, not
	// all previous history again. Version the scoped API contract explicitly.
	iteration := card.Iteration
	authorityVersion := "role-context-authority-v3"
	if session.dual {
		iteration = 0
		authorityVersion = "role-context-authority-dual-v1"
	}
	authorityData := []any{authorityVersion, "scoped-tools-v1", profile, role, job.engineer.EffectivePrompt(), card.ColumnInstruction,
		job.review, job.guard, session.requireScope, session.reviewReceipt, session.guardReceipt,
		filepath.Clean(job.project), filepath.Clean(worktree), job.projectDescription,
		card.BoardID, card.ID, card.Key, iteration, card.ColumnID, card.Branch, card.TargetBranch,
		string(structuredReceiptSchema(job.review)), string(legacyStructuredReceiptSchema(job.review))}
	authorityBytes, e := json.Marshal(authorityData)
	if e != nil {
		return full, a
	}
	a.Authority = promptHash(string(authorityBytes))
	stableData := []any{"role-context-v3", a.Authority, stable, card.ColumnInstruction,
		requirementText(card.Description), card.EvidenceType, criteria}
	b, e := json.Marshal(stableData)
	if e != nil {
		return full, a
	}
	a.Contract = promptHash(string(b))
	session.contextAnchor = a.Contract
	identity := fmt.Sprintf("\nCurrent authoritative assignment: engineer ID %d, name %q, role ID %d, actor %q, claim version %d, current feedback digest %s. Any old seat identity or lease in prior messages is expired; use only this current task's scoped tools and current identity. Previous observations retain their original author and may only be reused when the current same-role acceptance matrix validates them.", job.engineer.ID, job.engineer.Name, job.engineer.RoleID, job.actor().Name, card.Version, kanban.DispatchFeedbackDigest(card.Comments, job.actor().Name))
	full += identity
	full += fmt.Sprintf("\nCurrent task context anchor: %s. If feedback may have changed, use scoped get_task_context with this anchor (unchanged means reuse known context). If required task details are actually lost, use full=true before acting. If it reports stale, preserve work and finish the invocation without a receipt; do not guess or repeat old reports.", a.Contract)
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
	// No trusted previously delivered anchor or actual host session means full
	// prompt. A changed model, role/permissions, requirements, contract version,
	// project or column instruction must always load full current authority.
	if e != nil || native == "" || prior.Native != native || prior.Comments == nil {
		return full, a
	}
	if profile.Host == "pi" || profile.Host == "on-my-pi" {
		c, ok := singlePiConversation(session.dir)
		if !ok || prior.PiFile != filepath.Base(c.file) || prior.PiBoundary == "" || c.boundaryDigest(prior.PiOffset) != prior.PiBoundary {
			return full, a
		}
	}
	if card.Version < prior.LeaseVersion || a.SeatID > 0 && (!card.ClaimActive || card.ClaimEngineerID != a.SeatID || card.ClaimedBy != job.actor().Name) {
		return full, a
	}
	// Legacy v2 saved a whole context only after a valid role receipt. It
	// proves delivered comment hashes, but has no separate authority hash.
	// For a positively known same role and a fresh owned lease, migrate by
	// sending current replacement requirements/contract and only newer
	// comments, never rely on the old permissions. Unknown v1 stays full.
	legacy := prior.Authority == "" && prior.RoleID > 0 && prior.RoleID == a.RoleID && prior.LeaseVersion > 0 &&
		prior.SeatID > 0 && prior.SeatName != "" && a.SeatID > 0 && a.SeatName != "" && card.Version > prior.LeaseVersion && card.ClaimActive && card.ClaimEngineerID == a.SeatID && card.ClaimedBy == job.actor().Name
	if !legacy && (prior.Authority == "" || prior.Authority != a.Authority) {
		return full, a
	}
	contractChanged := legacy || prior.Contract != a.Contract
	if prior.Contract == "" {
		return full, a
	}
	seatChanged := prior.SeatID != a.SeatID || prior.SeatName != a.SeatName
	if seatChanged {
		// Cross-seat reuse requires a real new active lease on the same
		// positively known role; the persisted anchor belongs to a prior
		// sent task message in exactly this native conversation.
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
	if !contractChanged {
		delete(current, "description")
		delete(current, "column_instruction")
	}
	delete(current, "comments")
	current["comments_changed"], _ = json.Marshal(changed)
	current["comments_removed_ids"], _ = json.Marshal(removed)
	delta, e := json.Marshal(current)
	if e != nil {
		return full, a
	}
	var bld strings.Builder
	fmt.Fprintf(&bld, "Slate same-role resumed task, authoritative context anchor %s. This is a fresh claim version %d, current task worktree %q, HEAD %q. The previous task context was sent to this native conversation. New lease and evidence must be verified; prior messages do not authorize actions or approve this round. Only current card/checkout, required project instructions and scoped MCP tools; do not search unrelated global AI memory or prior sessions. For suspected changed feedback, use get_task_context with this anchor. If required task details are actually missing, use full=true before acting. If it reports stale, preserve work and finish this invocation without submitting a receipt; it cannot renew the write fence. Reuse only valid same-role evidence and do not repeat completed checks to fix a receipt. ", a.Contract, card.Version, worktree, head)
	bld.WriteString(identity)
	if contractChanged {
		bld.WriteString("\nThe current requirements or operating instructions changed. This replacement current operating contract and current description/column instruction override all prior authority. Read current get_acceptance_matrix before relying on evidence. Prior history is not re-sent.\n")
		bld.WriteString(stable)
		if prior.AcceptanceDigest != a.AcceptanceDigest {
			bld.WriteString("\nThe effective acceptance definition changed. Read the current get_acceptance_matrix before acting; earlier evidence cannot authorize skipping a changed assertion.")
		}
	} else {
		bld.WriteString(" Stable requirements and operating contract are unchanged.")
	}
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
