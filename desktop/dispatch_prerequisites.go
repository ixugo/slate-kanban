package desktop

import (
	"context"
	"net/http"
	"sync"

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
	var requests sync.Mutex
	var closed, deferred, searched, attempted bool
	tools := mcpapi.ReviewTools(func(words []string) ([]kanban.PreparationHit, error) {
		mu.Lock()
		defer mu.Unlock()
		if closed || deferred || resultAlreadySubmitted(session) {
			return nil, kanban.ErrInvalidInput
		}
		_, hits, err := d.core.PrepareDispatch(run, job.actor(), card, kanban.DispatchPreparation{Keywords: words, ReviewSearch: true})
		if err == nil {
			searched = true
		}
		return hits, err
	}, func(in kanban.ReviewDeferral) ([]string, error) {
		mu.Lock()
		defer mu.Unlock()
		attempted = true
		if closed || deferred || !searched || resultAlreadySubmitted(session) {
			return nil, kanban.ErrInvalidInput
		}
		if err := checkoutUnchanged(run, dir, before); err != nil {
			return nil, err
		}
		keys, err := d.core.DeferReview(run, job.actor(), card, job.flow.inbox, job.flow.todo, job.flow.dev, in)
		deferred = err == nil
		return keys, err
	}, session.resultTool)
	url, stop, err := serveDispatchTools(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Lock()
		defer requests.Unlock()
		tools.ServeHTTP(w, r)
		mu.Lock()
		defer mu.Unlock()
		if deferred || (session.resultTool != nil && session.resultTool.Exhausted()) {
			_ = http.NewResponseController(w).Flush()
			cancel()
		}
	}))
	if err != nil {
		return dispatchReply{}, err
	}
	defer stop()
	session.reviewURL = url
	reply, err := d.host(run, profile, dir, prompt+reviewPrerequisitePrompt, false, session)
	mu.Lock()
	defer mu.Unlock()
	closed = true
	if deferred {
		return dispatchReply{deferred: true}, nil
	}
	if attempted && err == nil && (reply.Outcome == "passed" || reply.Outcome == outcomeContinue) {
		return dispatchReply{}, kanban.ErrInvalidInput
	}
	return reply, err
}
