package desktop

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

const reviewPrerequisitePrompt = `
Ordinary defects must follow normal failed review. Only for proven, independently deliverable missing prerequisites, use Slate MCP search_cards first. Reuse open tasks, never duplicate or introduce mutual dependencies. Then call defer_review once with existing_ids, create (plan before creating each missing todo, with title and description containing scope, implementation steps and executable checks with inputs and expected results), reason (concrete evidence and why blocked), and resume ("development" for more implementation, "review" if only rechecking is needed). This appends waits_on and ends the run. Do not approve, merge or deliver. If deferral fails, never treat that as a pass.`

func (d *dispatchRun) reviewWithTools(ctx context.Context, job dispatchJob, profile dispatchProfile, dir, before, prompt string, session dispatchSession, expected *kanban.CardDetail) (dispatchReply, error) {
	card, err := d.checkDispatchInputs(ctx, job, expected)
	if err != nil {
		return dispatchReply{}, err
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var closed, deferred, searched, attempted bool
	var deferralGateFailure error
	// Business callbacks share the MCP operation gate; this state lock is
	// never held while reading, mutating or waiting on the store.
	tools, drain := mcpapi.ReviewToolsScoped(func(callCtx context.Context, words []string) ([]kanban.PreparationHit, error) {
		callCtx, stop := context.WithCancel(callCtx)
		defer stop()
		unlink := context.AfterFunc(run, stop)
		defer unlink()
		mu.Lock()
		allowed := !closed && !deferred && !resultAlreadySubmitted(session) && (session.resultTool == nil || !session.resultTool.Exhausted())
		mu.Unlock()
		if !allowed || callCtx.Err() != nil {
			return nil, kanban.ErrInvalidInput
		}
		_, hits, err := d.core.PrepareDispatch(callCtx, job.actor(), card, kanban.DispatchPreparation{Keywords: words, ReviewSearch: true})
		if err == nil {
			mu.Lock()
			searched = true
			mu.Unlock()
		}
		return hits, err
	}, func(callCtx context.Context, in kanban.ReviewDeferral) ([]string, error) {
		callCtx, stop := context.WithCancel(callCtx)
		defer stop()
		unlink := context.AfterFunc(run, stop)
		defer unlink()
		mu.Lock()
		allowed := !closed && !deferred && searched && !resultAlreadySubmitted(session) && (session.resultTool == nil || !session.resultTool.Exhausted())
		mu.Unlock()
		if !allowed || callCtx.Err() != nil {
			return nil, kanban.ErrInvalidInput
		}
		if err := checkoutUnchanged(callCtx, dir, before); err != nil {
			return nil, err
		}
		keys, err := d.core.DeferReview(callCtx, job.actor(), card, job.flow.inbox, job.flow.todo, job.flow.dev, in)
		if err == nil {
			mu.Lock()
			deferred = true
			mu.Unlock()
		}
		return keys, err
	}, mcpapi.ReviewToolHooks{BeforeDefer: func() {
		mu.Lock()
		if !closed {
			attempted = true
		}
		mu.Unlock()
	}, DeferGateFailure: func(err error) { mu.Lock(); deferralGateFailure = err; mu.Unlock() }}, session.resultTool)
	url, stop, err := serveDispatchTools(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tools.ServeHTTP(w, r)
		mu.Lock()
		wasDeferred := deferred
		mu.Unlock()
		if wasDeferred || (session.resultTool != nil && session.resultTool.Exhausted() && !errors.Is(session.resultTool.LastFailure(), errReviewFeedbackChanged)) {
			_ = http.NewResponseController(w).Flush()
			cancel()
		}
	}))
	if err != nil {
		return dispatchReply{}, err
	}
	defer stop()
	session.reviewURL = url
	session.stopTools = stop
	if session.resultTool.HasFixedAcceptance() {
		prompt += "\nA trusted project-specific fixed small Go verification plan is available: use run_fixed_acceptance once for its exact tests and registered evidence, instead of manually starting/running/finishing those same checks. Independently inspect the code and test coverage; inspect any failure or missing assertion and use the normal workflow when necessary. This tool is not an approval, and never skip an unverified criterion."
	}
	reply, err := d.host(run, profile, dir, prompt, false, session)
	mu.Lock()
	closed = true
	mu.Unlock()
	if session.resultTool != nil {
		session.resultTool.Seal()
	}
	cancel()
	stop()
	// Deferral may have committed while the native host was finishing. Do not
	// publish a second verdict until its bounded business operation has ended.
	waitCtx, cancelWait := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelWait()
	if e := drain(waitCtx); e != nil {
		return dispatchReply{}, errors.Join(errHostMCPTimeout, e)
	}
	mu.Lock()
	defer mu.Unlock()
	if deferred {
		return dispatchReply{deferred: true}, nil
	}
	if deferralGateFailure != nil {
		return dispatchReply{}, errors.Join(errHostMCPTimeout, deferralGateFailure)
	}
	if attempted && err == nil && (reply.Outcome == "passed" || reply.Outcome == outcomeContinue) {
		return dispatchReply{}, kanban.ErrInvalidInput
	}
	return reply, err
}
