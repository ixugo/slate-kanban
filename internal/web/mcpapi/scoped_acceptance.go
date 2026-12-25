package mcpapi

import (
	"context"
	"crypto/sha256"
	json "encoding/json/v2"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

// AcceptanceCore is shared by the public MCP tools and the run-local adapter.
// No arbitrary card, actor, or filesystem capability is exposed.
type AcceptanceCore interface {
	GetAcceptanceMatrix(context.Context, int64, *kanban.AcceptanceTarget) (kanban.AcceptanceMatrix, error)
	ClassifyBaselineFailure(context.Context, kanban.Actor, kanban.ClassifyBaselineFailureInput) (kanban.BaselineFailureClassification, error)
	CorrectAcceptanceEvidence(context.Context, kanban.Actor, kanban.CorrectAcceptanceEvidenceInput) (kanban.AcceptanceEvidenceCorrection, error)
	PutAcceptanceCriterion(context.Context, kanban.Actor, int64, kanban.AcceptanceCriterion) error
	RecordAcceptanceEvidenceWithSource(context.Context, kanban.Actor, int64, []kanban.AcceptanceEvidenceInput, string) ([]kanban.AcceptanceEvidence, error)
	StartTestRun(context.Context, kanban.Actor, kanban.StartTestInput) (kanban.TestRun, error)
	FinishTestRun(context.Context, kanban.Actor, kanban.FinishTestInput) (kanban.TestRun, error)
	StartAcceptanceBatch(context.Context, kanban.Actor, kanban.StartAcceptanceBatchInput) ([]kanban.AcceptanceBatchStarted, error)
	FinishAcceptanceBatch(context.Context, kanban.Actor, kanban.FinishAcceptanceBatchInput) ([]kanban.AcceptanceBatchFinished, error)
}

type acceptanceScope struct {
	core            AcceptanceCore
	card            int64
	actor           kanban.Actor
	check           func(context.Context) error
	fence           kanban.AcceptanceFence
	observedTarget  func(context.Context) (string, bool, error)
	mu              sync.Mutex
	runScopes       map[string]kanban.AcceptanceRunScope
	finishedChanged map[string]bool
	compactMatrix   bool
	reviewMatrix    bool
	lastMatrix      [32]byte
	lastMatrixSet   bool
	lastFullMatrix  [32]byte
	lastFullSet     bool
	recoveryUsed    bool
}

// ScopeAcceptance is configured before serving the formal run, never during
// a receipt-only correction. The check fences the current dispatch snapshot.
func (t *ResultTool) ScopeAcceptance(core AcceptanceCore, card int64, actor kanban.Actor, fence kanban.AcceptanceFence, check func(context.Context) error) {
	t.acceptance = &acceptanceScope{core: core, card: card, actor: actor, check: check, fence: fence, runScopes: make(map[string]kanban.AcceptanceRunScope), finishedChanged: make(map[string]bool)}
}

// CompactAcceptanceMatrix enables the desktop role-local model projection.
// Full persisted proofs stay in Core; an explicit history request is unchanged.
// The run knows its role before serving any tool, never trusts model input.
func (t *ResultTool) CompactAcceptanceMatrix(review bool) {
	if t.acceptance != nil {
		t.acceptance.compactMatrix, t.acceptance.reviewMatrix = true, review
	}
}

// BindAcceptanceTarget supplies the authoritative, local Git identity. A dirty
// worktree can record real observations but cannot prove the unmodified commit.
func (t *ResultTool) BindAcceptanceTarget(observe func(context.Context) (string, bool, error)) {
	if t.acceptance != nil {
		t.acceptance.observedTarget = observe
	}
}

// Scoped labels are machine bookkeeping, not free-text control signals.
// Preserve valid legacy identifiers, turn other nonempty values into stable
// opaque labels, and never fabricate an absent request ID or actual command.
func acceptanceMachineLabel(prefix, value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	valid := len(value) > 0 && len(value) <= 48
	for i, r := range value {
		alnum := r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
		if !alnum && (i == 0 || r != '.' && r != '_' && r != '-') {
			valid = false
			break
		}
	}
	if valid {
		return value
	}
	digest := sha256.Sum256([]byte(value))
	return fmt.Sprintf("%s-%x", prefix, digest[:16])
}

func acceptanceEnvironmentLabel(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return runtime.GOOS + "-" + runtime.GOARCH
	}
	return acceptanceMachineLabel("environment", strings.Join(strings.Fields(value), "-"))
}

func (a *acceptanceScope) bindTarget(ctx context.Context, target *kanban.AcceptanceTarget) error {
	if a.observedTarget == nil || target == nil {
		return nil
	}
	revision, dirty, err := a.observedTarget(ctx)
	if err != nil {
		return err
	}
	target.Revision, target.WorktreeDirty = revision, dirty
	target.Environment = acceptanceEnvironmentLabel(target.Environment)
	return nil
}

func (a *acceptanceScope) remember(run string, scope kanban.AcceptanceRunScope) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.runScopes[run] = scope
}
func (a *acceptanceScope) lookup(run string) (kanban.AcceptanceRunScope, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	scope, ok := a.runScopes[run]
	return scope, ok
}

// Scoped inputs need not repeat the card identity or the previously bound test
// scope at finish. Explicit legacy fields are still accepted for this task.
type scopedMatrixIn struct {
	CardID      int64                    `json:"card_id,omitempty"`
	Target      *kanban.AcceptanceTarget `json:"target,omitempty"`
	History     bool                     `json:"history,omitempty"`
	Full        bool                     `json:"full,omitempty" jsonschema:"Return full current-role proof once per snapshot; do not repeat a known matrix"`
	CriterionID string                   `json:"criterion_id,omitempty" jsonschema:"Return detailed current-role proof for one known acceptance criterion"`
	Recover     string                   `json:"recover,omitempty" jsonschema:"Only after actual context loss, use the recovery token returned by an unchanged response; one full recovery per unchanged snapshot"`
}
type scopedCorrectionIn struct {
	CardID     int64                               `json:"card_id,omitempty"`
	Version    int64                               `json:"version,omitempty"`
	Correction kanban.AcceptanceEvidenceCorrection `json:"correction"`
}

// Scoped callers reference existing immutable criteria by ID. Assertion is
// optional solely for legacy clients and explicit new criteria; a conflicting
// legacy assertion is rejected rather than silently changing its meaning.
type scopedCriterionRef struct {
	ID        string `json:"id"`
	Assertion string `json:"assertion,omitempty" jsonschema:"Legacy only; omit for an existing criterion ID"`
}
type scopedAcceptanceScope struct {
	CriterionID string                  `json:"criterion_id"`
	Assertion   string                  `json:"assertion,omitempty" jsonschema:"Legacy only; omit for an existing criterion ID"`
	Target      kanban.AcceptanceTarget `json:"target"`
}
type scopedStartBatchRun struct {
	RequestID            string                `json:"request_id"`
	Command              string                `json:"command"`
	Scope                string                `json:"scope"`
	Acceptance           scopedAcceptanceScope `json:"acceptance,omitempty,omitzero" jsonschema:"Existing criterion ID and actual target; omit assertion. Omit acceptance on exact retry_of_run_id"`
	RetryOfRunID         string                `json:"retry_of_run_id,omitempty"`
	AdditionalAcceptance []scopedCriterionRef  `json:"additional_acceptance,omitempty" jsonschema:"IDs of other actual assertions in this same real suite; omit assertion"`
	Rerun                bool                  `json:"rerun,omitempty"`
}
type scopedStartBatchIn struct {
	CardID int64                 `json:"card_id,omitempty"`
	Runs   []scopedStartBatchRun `json:"runs" jsonschema:"Actual tests about to start; one suite can cover multiple existing criterion IDs"`
}
type scopedBatchObservation struct {
	CriterionID     string `json:"criterion_id"`
	Assertion       string `json:"assertion,omitempty" jsonschema:"Legacy only; omit for an existing criterion ID"`
	Outcome         string `json:"outcome"`
	SourceCommentID int64  `json:"source_comment_id,omitempty"`
}
type scopedFinishBatchRun struct {
	RunID              string                   `json:"run_id"`
	ExitCode           *int                     `json:"exit_code,omitempty"`
	Interrupted        bool                     `json:"interrupted,omitempty"`
	Scope              *scopedAcceptanceScope   `json:"scope,omitempty" jsonschema:"Only legacy fallback; the current run is already bound to its start scope"`
	Outcome            string                   `json:"outcome"`
	SourceCommentID    int64                    `json:"source_comment_id,omitempty"`
	AdditionalEvidence []scopedBatchObservation `json:"additional_evidence,omitempty" jsonschema:"Actual conclusion for each additional prebound criterion ID; omit assertion"`
}

func (a *acceptanceScope) authoritativeCriteria(ctx context.Context) (map[string]string, error) {
	matrix, err := a.core.GetAcceptanceMatrix(ctx, a.card, nil)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(matrix.Items))
	for _, item := range matrix.Items {
		out[item.ID] = item.Assertion
	}
	return out, nil
}
func resolveScopedCriterion(known map[string]string, id, legacy string, allowLegacyNew bool) (kanban.AcceptanceCriterion, error) {
	if assertion, ok := known[id]; ok {
		if legacy != "" && legacy != assertion {
			return kanban.AcceptanceCriterion{}, kanban.ErrInvalidInput.WithMsg("criterion assertion differs from the authoritative card; omit assertion and reference the existing ID")
		}
		return kanban.AcceptanceCriterion{ID: id, Assertion: assertion}, nil
	}
	if allowLegacyNew && id != "" && legacy != "" {
		// Preserve the old explicit-new-assertion behavior. Core performs all
		// authorization, description ownership and validation atomically.
		return kanban.AcceptanceCriterion{ID: id, Assertion: legacy}, nil
	}
	return kanban.AcceptanceCriterion{}, kanban.ErrInvalidInput.WithMsg("unknown acceptance criterion ID; use get_acceptance_matrix or explicitly register a new criterion")
}
func resolveScopedAcceptance(known map[string]string, scope scopedAcceptanceScope, allowLegacyNew bool) (kanban.AcceptanceRunScope, error) {
	item, err := resolveScopedCriterion(known, scope.CriterionID, scope.Assertion, allowLegacyNew)
	if err != nil {
		return kanban.AcceptanceRunScope{}, err
	}
	return kanban.AcceptanceRunScope{CriterionID: item.ID, Assertion: item.Assertion, Target: scope.Target}, nil
}

type scopedFinishBatchIn struct {
	CardID     int64                  `json:"card_id,omitempty"`
	Runs       []scopedFinishBatchRun `json:"runs"`
	SourceBody string                 `json:"source_body,omitempty"`
}

func (t *ResultTool) HasAcceptanceScope() bool { return t != nil && t.acceptance != nil }

func scopedAcceptanceTool[I any](s *mcp.Server, t *ResultTool, gate scopedOperationGate, name, desc string, write bool, card func(I) int64, call func(context.Context, I) (any, error)) {
	k := kindRead
	if write {
		k = kindWrite
	}
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc, Annotations: k.annotations()}, func(parent context.Context, _ *mcp.CallToolRequest, in I) (*mcp.CallToolResult, any, error) {
		ctx, cancel := context.WithTimeout(parent, 8*time.Second)
		defer cancel()
		release, err := gate.acquire(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer release()
		t.mu.Lock()
		closed := t.sealed || t.terminal || len(t.accepted) != 0 || t.attempts >= t.limit
		t.mu.Unlock()
		if closed || card(in) != 0 && card(in) != t.acceptance.card {
			return nil, nil, kanban.ErrInvalidInput
		}
		if err := t.acceptance.check(ctx); err != nil {
			return nil, nil, err
		}
		out, err := call(kanban.WithAcceptanceFence(ctx, t.acceptance.fence), in)
		if err == nil && t.acceptance.compactMatrix && (name == "get_acceptance_matrix" || name == "start_acceptance_batch" || name == "finish_acceptance_batch" || name == "run_fixed_acceptance") {
			// Text-only is the interoperable MCP tool response. The scoped
			// model tool does not advertise an outputSchema that would require
			// structuredContent. Public and legacy tools remain unchanged.
			raw, err := json.Marshal(out)
			if err != nil {
				return nil, nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, nil, nil
		}
		return nil, out, err
	})
}

// compactRoleMatrix preserves every criterion, state and same-role proof.
// Peer proofs can only be historical context, never reusable by this role.
func compactRoleMatrix(m kanban.AcceptanceMatrix, review bool) kanban.AcceptanceMatrix {
	m.Items = append([]kanban.AcceptanceMatrixItem(nil), m.Items...)
	for i := range m.Items {
		peer := &m.Items[i].Review
		if review {
			peer = &m.Items[i].Development
		}
		if proof := peer.Evidence; proof != nil {
			peer.Reason = strings.TrimSpace(fmt.Sprintf("%s Peer observation: %s (run %s, source comment %d); use history=true for full proof; not reusable in this role.", peer.Reason, proof.Outcome, proof.RunID, proof.SourceCommentID))
			peer.Evidence = nil
		}
	}
	return m
}

// summarizeRoleMatrix omits duplicated identity/fence metadata from the
// model-facing view. The exact current-role target is retained, including dirty
// status, so the model can request an authoritative match, never infer reuse.
func summarizeRoleMatrix(m kanban.AcceptanceMatrix, review bool) map[string]any {
	status := func(s kanban.AcceptanceStatus, own bool) map[string]any {
		out := map[string]any{"state": s.State}
		if s.Reason != "" {
			out["reason"] = s.Reason
		}
		if p := s.Evidence; p != nil {
			evidence := map[string]any{"outcome": p.Outcome, "run_id": p.RunID, "source_comment_id": p.SourceCommentID}
			if own {
				evidence["scope"] = map[string]any{"target": p.Scope.Target}
			}
			out["evidence"] = evidence
		}
		return out
	}
	items := make([]map[string]any, 0, len(m.Items))
	for _, item := range m.Items {
		items = append(items, map[string]any{"id": item.ID, "assertion": item.Assertion,
			"development": status(item.Development, !review), "review": status(item.Review, review)})
	}
	return map[string]any{"items": items, "unprepared_description_items": m.UnpreparedDescriptionItems}
}

func (a *acceptanceScope) projectMatrix(m kanban.AcceptanceMatrix, in scopedMatrixIn) (any, error) {
	if !a.compactMatrix {
		return m, nil
	}
	if in.CriterionID != "" {
		// Detail is explicitly scoped to one known criterion. No evidence is
		// rewritten and no criterion can be selected outside the claimed card.
		for _, item := range m.Items {
			if item.ID != in.CriterionID {
				continue
			}
			detail := kanban.AcceptanceMatrix{Items: []kanban.AcceptanceMatrixItem{item}, UnpreparedDescriptionItems: m.UnpreparedDescriptionItems}
			if in.History {
				for _, e := range m.History {
					if e.Scope.CriterionID == item.ID {
						detail.History = append(detail.History, e)
					}
				}
				return detail, nil
			}
			return compactRoleMatrix(detail, a.reviewMatrix), nil
		}
		return nil, kanban.ErrInvalidInput.WithMsg("unknown acceptance criterion")
	}
	if in.History {
		return m, nil
	}
	detail := compactRoleMatrix(m, a.reviewMatrix)
	if in.Target != nil {
		return detail, nil
	} // authoritative exact lookup, never elide
	raw, err := json.Marshal(detail)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(raw)
	token := fmt.Sprintf("%x", digest[:12])
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.lastMatrixSet || a.lastMatrix != digest {
		a.lastMatrix, a.lastMatrixSet = digest, true
		a.lastFullSet, a.recoveryUsed = false, false
		if in.Full {
			a.lastFullMatrix, a.lastFullSet = digest, true
			return detail, nil
		}
		return summarizeRoleMatrix(m, a.reviewMatrix), nil
	}
	if in.Recover != "" {
		if in.Recover == token && !a.recoveryUsed {
			a.recoveryUsed = true
			a.lastFullMatrix, a.lastFullSet = digest, true
			return detail, nil
		}
	}
	if in.Full && (!a.lastFullSet || a.lastFullMatrix != digest) {
		a.lastFullMatrix, a.lastFullSet = digest, true
		return detail, nil
	}
	marker := map[string]any{"unchanged": true, "items_count": len(m.Items), "message": "Reuse the previous matrix; if context was lost use recover once, or query a specific criterion_id."}
	if !a.recoveryUsed {
		marker["recovery_token"] = token
	}
	ids := make([]string, 0, len(m.Items))
	for _, item := range m.Items {
		ids = append(ids, item.ID)
	}
	marker["criterion_ids"] = ids
	return marker, nil
}

func (t *ResultTool) registerAcceptance(s *mcp.Server, gate scopedOperationGate) {
	a := t.acceptance
	if a == nil {
		return
	}
	scopedAcceptanceTool(s, t, gate, "get_acceptance_matrix", "Read minimal current-role acceptance summary; omit card_id. For exact proof reuse provide target (Slate binds Git revision); criterion_id fetches one full current-role proof; history=true includes peer evidence. Repeated full reads return unchanged. Only after actual context loss use the returned recovery_token as recover once.", false, func(in scopedMatrixIn) int64 { return in.CardID }, func(ctx context.Context, in scopedMatrixIn) (any, error) {
		if err := a.bindTarget(ctx, in.Target); err != nil {
			return nil, err
		}
		m, err := a.core.GetAcceptanceMatrix(ctx, a.card, in.Target)
		if err != nil {
			return nil, err
		}
		if !in.History {
			m.History = nil
		}
		return a.projectMatrix(m, in)
	})
	scopedAcceptanceTool(s, t, gate, "classify_baseline_failure", "Independent review only: retain actual failed target and recorded fixed baseline runs; compare complete machine-generated normalized diagnostic identity multisets, not counts. Provide another actual passed assertion proof; keep source logs. Slate binds card/version. Reviewer-reported, not host-captured.", true, func(in kanban.ClassifyBaselineFailureInput) int64 { return in.CardID }, func(ctx context.Context, in kanban.ClassifyBaselineFailureInput) (any, error) {
		in.CardID = a.card
		if in.Version == 0 {
			in.Version = a.fence.ClaimVersion()
		}
		return a.core.ClassifyBaselineFailure(ctx, a.actor, in)
	})
	scopedAcceptanceTool(s, t, gate, "correct_acceptance_evidence", "Only correct an explicitly misbound blocked proof from a successful run, using a current valid independent replacement proof in the same role. Never retract a real failed test. Slate binds card/version; old evidence is preserved.", true, func(in scopedCorrectionIn) int64 { return in.CardID }, func(ctx context.Context, in scopedCorrectionIn) (any, error) {
		in.CardID = a.card
		if in.Version == 0 {
			in.Version = a.fence.ClaimVersion()
		}
		return a.core.CorrectAcceptanceEvidence(ctx, a.actor, kanban.CorrectAcceptanceEvidenceInput{CardID: in.CardID, Version: in.Version, Correction: in.Correction})
	})
	scopedAcceptanceTool(s, t, gate, "start_acceptance_batch", "Start actual test runs immediately before execution. Omit card_id and revision; Slate binds them. For existing criteria give criterion_id and additional_acceptance IDs only, omit assertion; Slate restores the authoritative exact text. One real suite may bind additional_acceptance assertions sharing its target; only group separate runs which actually start together. For a real retry of the exact same failed scenario, use retry_of_run_id with a NEW request_id; omit acceptance and Slate restores the immutable scope after verifying Git target. Put fixture repair notes in finish source_body, never in target.parameters. If any actual target condition differs, start a new explicit target. Never bind unrelated criteria to a run.", true, func(in scopedStartBatchIn) int64 { return in.CardID }, func(ctx context.Context, in scopedStartBatchIn) (any, error) {
		known, err := a.authoritativeCriteria(ctx)
		if err != nil {
			return nil, err
		}
		runs := make([]kanban.AcceptanceBatchStart, 0, len(in.Runs))
		for i, submitted := range in.Runs {
			converted := kanban.AcceptanceBatchStart{RequestID: submitted.RequestID, Command: submitted.Command, Scope: submitted.Scope, Rerun: submitted.Rerun, RetryOfRunID: submitted.RetryOfRunID}
			if submitted.Acceptance != (scopedAcceptanceScope{}) {
				converted.Acceptance, err = resolveScopedAcceptance(known, submitted.Acceptance, true)
				if err != nil {
					return nil, fmt.Errorf("runs[%d]: %w", i, err)
				}
			}
			for _, ref := range submitted.AdditionalAcceptance {
				criterion, e := resolveScopedCriterion(known, ref.ID, ref.Assertion, true)
				if e != nil {
					return nil, fmt.Errorf("runs[%d]: %w", i, e)
				}
				converted.AdditionalAcceptance = append(converted.AdditionalAcceptance, criterion)
			}
			runs = append(runs, converted)
			run := &runs[len(runs)-1]
			run.RequestID = acceptanceMachineLabel("request", run.RequestID)
			run.Command = acceptanceMachineLabel("command", run.Command)
			run.Scope = acceptanceMachineLabel("scope", run.Scope)
			if run.RetryOfRunID != "" && a.observedTarget != nil {
				revision, dirty, err := a.observedTarget(ctx)
				if err != nil {
					return nil, err
				}
				run.RetryObservedRevision = revision
				run.RetryObservedDirty = &dirty
				if run.Acceptance != (kanban.AcceptanceRunScope{}) {
					run.Acceptance.Target.Revision = revision
					run.Acceptance.Target.WorktreeDirty = dirty
					run.Acceptance.Target.Environment = acceptanceEnvironmentLabel(run.Acceptance.Target.Environment)
				}
			} else if err := a.bindTarget(ctx, &run.Acceptance.Target); err != nil {
				return nil, err
			}
		}
		rows, err := a.core.StartAcceptanceBatch(ctx, a.actor, kanban.StartAcceptanceBatchInput{CardID: a.card, Desktop: true, Runs: runs})
		if err == nil {
			for i, row := range rows {
				scope := runs[i].Acceptance
				if row.Acceptance != nil {
					scope = *row.Acceptance
				}
				a.remember(row.RunID, scope)
			}
		}
		return map[string]any{"runs": rows}, err
	})
	scopedAcceptanceTool(s, t, gate, "finish_acceptance_batch", "Finish recorded test UUIDs and attach actual observations. Omit card_id and scope (bound at start); provide real exit status, outcome and additional_evidence by prebound criterion ID only (omit assertion).", true, func(in scopedFinishBatchIn) int64 { return in.CardID }, func(ctx context.Context, in scopedFinishBatchIn) (any, error) {
		known, err := a.authoritativeCriteria(ctx)
		if err != nil {
			return nil, err
		}
		finish := kanban.FinishAcceptanceBatchInput{CardID: a.card, Desktop: true, SourceBody: in.SourceBody}
		changed := make(map[string]bool)
		var currentRevision string
		var currentDirty bool
		if a.observedTarget != nil {
			var err error
			currentRevision, currentDirty, err = a.observedTarget(ctx)
			if err != nil {
				return nil, err
			}
		}
		for _, r := range in.Runs {
			var legacyScope *kanban.AcceptanceRunScope
			if r.Scope != nil {
				resolved, e := resolveScopedAcceptance(known, *r.Scope, false)
				if e != nil {
					return nil, e
				}
				legacyScope = &resolved
			}
			additional := make([]kanban.AcceptanceBatchObservation, 0, len(r.AdditionalEvidence))
			for _, ref := range r.AdditionalEvidence {
				item, e := resolveScopedCriterion(known, ref.CriterionID, ref.Assertion, false)
				if e != nil {
					return nil, e
				}
				additional = append(additional, kanban.AcceptanceBatchObservation{CriterionID: item.ID, Assertion: item.Assertion, Outcome: ref.Outcome, SourceCommentID: ref.SourceCommentID})
			}
			scope, found := a.lookup(r.RunID)
			if found {
				if legacyScope != nil && (legacyScope.CriterionID != scope.CriterionID || legacyScope.Assertion != scope.Assertion || a.observedTarget == nil && *legacyScope != scope || a.observedTarget != nil && (legacyScope.Target.Binary != scope.Target.Binary || legacyScope.Target.Parameters != scope.Target.Parameters)) {
					return nil, kanban.ErrInvalidInput
				}
			} else if a.observedTarget == nil && legacyScope != nil {
				scope = *legacyScope
			} else {
				return nil, kanban.ErrInvalidInput
			}
			if a.observedTarget != nil {
				a.mu.Lock()
				previous, completed := a.finishedChanged[r.RunID]
				a.mu.Unlock()
				wasChanged := currentRevision != scope.Target.Revision || currentDirty != scope.Target.WorktreeDirty
				if completed {
					wasChanged = previous
				}
				changed[r.RunID] = wasChanged
				if wasChanged {
					// Preserve the actual exit code. A checkout changing during execution
					// cannot establish a reusable assertion about the original target.
					r.Outcome = "blocked"
					for i := range additional {
						additional[i].Outcome = "blocked"
					}
				}
			}
			finish.Runs = append(finish.Runs, kanban.AcceptanceBatchFinish{RunID: r.RunID, ExitCode: r.ExitCode, Interrupted: r.Interrupted, Scope: scope, Outcome: r.Outcome, SourceCommentID: r.SourceCommentID, AdditionalEvidence: additional})
		}
		rows, err := a.core.FinishAcceptanceBatch(ctx, a.actor, finish)
		out := map[string]any{"runs": rows}
		if err == nil {
			a.mu.Lock()
			for id, value := range changed {
				a.finishedChanged[id] = value
				if value {
					out["warning"] = "Checkout changed during test; actual exit recorded, acceptance evidence marked blocked. Do not claim committed-revision proof."
				}
			}
			a.mu.Unlock()
		}
		return out, err
	})
	scopedAcceptanceTool(s, t, gate, "put_acceptance_criterion", "Register a stable assertion from the current task requirements.", true, func(in acceptanceCriterionIn) int64 { return in.CardID }, func(ctx context.Context, in acceptanceCriterionIn) (any, error) {
		return map[string]any{"criterion": in.Criterion}, a.core.PutAcceptanceCriterion(ctx, a.actor, a.card, in.Criterion)
	})
	scopedAcceptanceTool(s, t, gate, "start_test_run", "Record an actual test start; supply acceptance scope before running. For independent fixed base comparison only set baseline_comparison=true with the actual clean fixed card BaseSHA tested in a separate checkout; explicitly reviewer-reported.", true, func(in kanban.StartTestInput) int64 { return in.CardID }, func(ctx context.Context, in kanban.StartTestInput) (any, error) {
		in.Desktop, in.CardID = true, a.card
		in.RequestID = acceptanceMachineLabel("request", in.RequestID)
		in.Command = acceptanceMachineLabel("command", in.Command)
		in.Scope = acceptanceMachineLabel("scope", in.Scope)
		if in.Acceptance != nil {
			if in.BaselineComparison {
				// This is explicitly reviewer-reported fixed-base comparison, not a
				// current-worktree assertion. Core independently checks fixed BaseSHA.
				in.Acceptance.Target.Environment = acceptanceEnvironmentLabel(in.Acceptance.Target.Environment)
			} else if err := a.bindTarget(ctx, &in.Acceptance.Target); err != nil {
				return nil, err
			}
			in.Revision, in.Environment = in.Acceptance.Target.Revision, in.Acceptance.Target.Environment
		}
		row, err := a.core.StartTestRun(ctx, a.actor, in)
		if err == nil && in.Acceptance != nil {
			a.remember(row.ID, *in.Acceptance)
		}
		return row, err
	})
	scopedAcceptanceTool(s, t, gate, "finish_test_run", "Record actual exit code or interruption for a run on this card.", true, func(in kanban.FinishTestInput) int64 { return in.CardID }, func(ctx context.Context, in kanban.FinishTestInput) (any, error) {
		in.Desktop, in.CardID = true, a.card
		return a.core.FinishTestRun(ctx, a.actor, in)
	})
	scopedAcceptanceTool(s, t, gate, "record_acceptance_evidence", "Atomically record real source_body observations and evidence referencing recorded tests on this card.", true, func(in acceptanceEvidenceBatchIn) int64 { return in.CardID }, func(ctx context.Context, in acceptanceEvidenceBatchIn) (any, error) {
		for i := range in.Evidence {
			item := &in.Evidence[i]
			if observed, ok := a.lookup(item.RunID); ok && a.observedTarget != nil {
				if item.Scope.Target.Binary != observed.Target.Binary || item.Scope.Target.Parameters != observed.Target.Parameters {
					return nil, kanban.ErrInvalidInput
				}
				item.Scope.Target = observed.Target
			} else if a.observedTarget != nil && item.RunID != "" {
				return nil, kanban.ErrInvalidInput
			}
		}
		rows, err := a.core.RecordAcceptanceEvidenceWithSource(ctx, a.actor, a.card, in.Evidence, in.SourceBody)
		return map[string]any{"evidence": rows}, err
	})
}
