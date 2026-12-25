package desktop

import (
	"cmp"
	"context"
	stdjson "encoding/json"
	"encoding/json/v2"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

type reviewGuardCore interface {
	ParkValidationGuard(context.Context, kanban.Actor, int64, kanban.ParkValidationGuardInput) error
	ClaimReviewGuard(context.Context, kanban.Actor, int64, kanban.ClaimReviewGuardInput) (*kanban.CardDetail, error)
	ResolveReviewGuard(context.Context, kanban.Actor, int64, kanban.ResolveReviewGuardInput) error
	ReleaseReviewGuard(context.Context, kanban.Actor, int64, kanban.ReleaseReviewGuardInput) error
}

func dispatchGuardAvailable(card *kanban.CardView, flow dispatchFlow, reserved map[int64]bool) bool {
	if card.PeerLane != nil {
		return false
	}
	stage := card.ColumnID == flow.dev
	if card.ReviewLoop != nil && card.ReviewLoop.Validation != nil {
		stage = card.ColumnID == card.ReviewLoop.Validation.ColumnID && (card.ColumnID == flow.dev || card.ColumnID == flow.review)
	}
	return card.ReviewGuardCandidate() && stage && !card.HumanOnly && !card.HumanGate && !card.PendingAcceptance && !card.Done && card.ArchivedAt == nil && !card.ClaimActive && card.AutoClaimAfter <= time.Now().UnixMilli() && !reserved[card.ID]
}

func guardOriginProfile(p dispatchProfile) *kanban.ReviewGuardProfile {
	return &kanban.ReviewGuardProfile{Host: p.Host, Model: p.Model, Effort: p.Effort}
}

func guardProfile(ctx context.Context, job dispatchJob, card *kanban.CardDetail) (dispatchProfile, error) {
	loop := card.ReviewLoop
	var profile dispatchProfile
	if loop.Validation != nil && loop.Validation.Profile.Model != "" {
		p := loop.Validation.Profile
		profile = dispatchProfile{Host: p.Host, Model: p.Model, Effort: p.Effort}
	} else if loop.Validation == nil && loop.Profile != nil && loop.Profile.Model != "" {
		profile = dispatchProfile{Host: loop.Profile.Host, Model: loop.Profile.Model, Effort: loop.Profile.Effort}
	} else if job.peers != nil {
		origin := loop.ReviewerID
		if loop.Validation != nil {
			origin = loop.Validation.OriginEngineerID
		}
		for _, e := range job.peers.Engineers {
			if e.ID == origin {
				profile = job.guardProfiles[cmp.Or(e.RoleID, e.ID)]
				break
			}
		}
	}
	if profile.Model == "" || !profile.valid(ctx) {
		return dispatchProfile{}, errors.New("origin review model unavailable")
	}
	if profile.Effort == "" {
		for _, effort := range []string{"high", "xhigh", "max"} {
			if slices.Contains(profile.allowedEfforts(ctx), effort) {
				profile.Effort = effort
				break
			}
		}
		if profile.Effort == "" {
			return dispatchProfile{}, errors.New("origin review model does not expose high effort")
		}
	}
	return profile, nil
}

func sessionReceiptSchema(session dispatchSession) stdjson.RawMessage {
	if !session.guardReceipt {
		return structuredReceiptSchema(session.reviewReceipt)
	}
	return stdjson.RawMessage(`{"type":"object","additionalProperties":false,"required":["action","reason"],"properties":{"action":{"type":"string","enum":["continue","dependency","inbox"]},"reason":{"type":"string"},"root_cause":{"type":"string"},"evidence_ids":{"type":"array","maxItems":32,"items":{"type":"integer"}},"targets":{"type":"array","maxItems":32,"items":{"type":"string"}},"estimated_tokens":{"type":"integer"},"success_probability":{"type":"integer"},"dependency_ids":{"type":"array","maxItems":16,"items":{"type":"integer"}},"new_dependencies":{"type":"array","maxItems":16,"items":{"type":"object","additionalProperties":false,"required":["title","description"],"properties":{"title":{"type":"string"},"description":{"type":"string"},"evidence_type":{"type":"string"}}}}}}`)
}

func parseGuardDecision(raw []byte) (kanban.ReviewGuardDecision, error) {
	var decision kanban.ReviewGuardDecision
	if err := json.Unmarshal(raw, &decision, json.RejectUnknownMembers(true)); err != nil {
		return decision, err
	}
	return decision, decision.Validate()
}

func (d *dispatchRun) handleReviewGuard(parent context.Context, job dispatchJob) (err error) {
	core, ok := d.core.(reviewGuardCore)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	actor := job.actor()
	card, err := core.ClaimReviewGuard(ctx, actor, job.id, kanban.ClaimReviewGuardInput{EngineerID: job.engineer.ID, LeaseMinutes: dispatchLeaseMinutes})
	if errors.Is(err, kanban.ErrCardClaimed) || errors.Is(err, kanban.ErrEngineerBusy) {
		return nil
	}
	if err != nil || card == nil {
		return err
	}
	if card.ClaimedBy != actor.Name || card.ReviewLoop == nil || card.ReviewLoop.GuardLeaseVersion == 0 {
		return nil
	}
	leaseVersion := card.ReviewLoop.GuardLeaseVersion
	resolved := false
	defer func() {
		if resolved {
			return
		}
		release, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer stop()
		failure := ""
		if parent.Err() == nil && err != nil {
			failure = "模型不可用、执行超时、宿主中断或结构化结论未通过校验"
		}
		_ = core.ReleaseReviewGuard(release, actor, job.id, kanban.ReleaseReviewGuardInput{Version: leaseVersion, EngineerID: job.engineer.ID, Failure: failure})
	}()
	// The post-claim snapshot can race a human edit. Release the actual
	// lease without contacting a model when its original version is stale.
	if card.Version != leaseVersion {
		return nil
	}
	profile, err := guardProfile(ctx, job, card)
	if err != nil {
		return err
	}
	digest := kanban.DispatchFeedbackDigest(card.Comments, actor.Name)
	input, err := d.buildGuardInput(ctx, card)
	if err != nil {
		return err
	}
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	requiredReads := map[int64]bool{}
	for _, c := range input.History {
		if c.Truncated {
			requiredReads[c.ID] = true
		}
	}
	var readEvidence sync.Map
	session := dispatchSession{structuredReceipt: true, guardReceipt: true}
	result, err := mcpapi.NewResultTool(sessionReceiptSchema(session), func(_ context.Context, raw stdjson.RawMessage) error {
		decision, e := parseGuardDecision(raw)
		if e != nil {
			return e
		}
		for _, id := range decision.EvidenceIDs {
			if !slices.ContainsFunc(card.Comments, func(c *kanban.Comment) bool { return c.ID == id && c.Body != "" }) {
				return errors.New("evidence ID must belong to this card")
			}
			if requiredReads[id] {
				if _, ok := readEvidence.Load(id); !ok {
					return errors.New("read the cited truncated comment via get_guard_evidence before deciding")
				}
			}
		}
		if decision.Action == "continue" && card.ReviewLoop.Validation != nil && !slices.Contains(decision.EvidenceIDs, card.ReviewLoop.Validation.EvidenceID) {
			return errors.New("cite the current actual operational failure comment")
		}
		for _, id := range decision.Targets {
			if !slices.ContainsFunc(card.ReviewLoop.GuardTargets(), func(r kanban.ReworkItem) bool { return r.ID == id }) {
				return errors.New("target must match a current blocker ID")
			}
		}
		return nil
	}, 3)
	if err != nil {
		return err
	}
	result.ScopeGuardEvidence(func(readCtx context.Context, id int64, offset int) (string, error) {
		latest, e := d.core.GetCardDetail(readCtx, card.ID)
		if e != nil {
			return "", e
		}
		if latest.Version != leaseVersion || !latest.ClaimActive || latest.ClaimedBy != actor.Name || latest.ClaimEngineerID != job.engineer.ID ||
			latest.ReviewLoop == nil || latest.ReviewLoop.GuardLeaseVersion != leaseVersion ||
			kanban.DispatchFeedbackDigest(latest.Comments, actor.Name) != digest {
			return "", kanban.ErrCardVersionConflict
		}
		page, e := guardEvidencePageOf(card, id, offset)
		if e == nil {
			readEvidence.Store(id, true)
		}
		return page, e
	})
	session.resultTool = result
	session.resultURL, session.stopTools, err = serveDispatchTools(result.Handler())
	if err != nil {
		return err
	}
	defer session.stopTools()
	prompt := guardPromptContract + "\nCurrent card: " + string(data)
	dir, err := os.MkdirTemp("", "slate-review-guard-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(dispatchRenewEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				latest, e := d.core.GetCardDetail(ctx, job.id)
				if e != nil || latest.Version != leaseVersion || !latest.ClaimActive || latest.ClaimedBy != actor.Name || kanban.DispatchFeedbackDigest(latest.Comments, actor.Name) != digest {
					cancel()
					return
				}
			}
		}
	}()
	hostCtx := withDispatchUsage(ctx, d.core, dispatchTranscriptKey{card.BoardID, card.ID}, "guard")
	_, err = d.host(hostCtx, profile, dir, prompt, true, session)
	if err != nil {
		return err
	}
	raw, ok := result.Accepted()
	if !ok {
		return errors.New("missing guard receipt")
	}
	decision, err := parseGuardDecision(raw)
	if err != nil {
		return err
	}
	if err = core.ResolveReviewGuard(ctx, actor, job.id, kanban.ResolveReviewGuardInput{Version: leaseVersion, EngineerID: job.engineer.ID, FeedbackDigest: digest, Decision: decision}); err != nil {
		return err
	}
	resolved = true
	return nil
}

func validationGuardRecovery(card *kanban.CardDetail) *kanban.ValidationGuardFailure {
	state := card.ReviewLoop
	if state == nil || state.GuardPending || state.Validation == nil || state.Decision == nil ||
		state.Decision.Action == "inbox" || state.Validation.ColumnID != card.ColumnID {
		return nil
	}
	return state.Validation
}
