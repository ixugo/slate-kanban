package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
)

func TestDesktopGuardFourthReviewUsesOriginalProfileAndRealMCP(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	reviewer := *board.Engineers[2]
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: reviewer.Name}
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Repeated defects", ColumnID: flow.review})
	p := kanban.ReviewGuardProfile{Host: "codex", Model: "gpt-6.1-terra", Effort: "high"}
	req := dispatchWorkRequest{engineer: reviewer, review: true, profile: dispatchProfile{Host: "claude", Model: "different-capacity-model", Effort: "low"}}
	d := dispatchRun{core: core}
	for i := 1; i <= 4; i++ {
		if _, e := core.ClaimCard(ctx, actor, card.ID, kanban.ClaimCardInput{EngineerID: reviewer.ID}); e != nil {
			t.Fatal(e)
		}
		r := kanban.FailedReview{Summary: "Independent actual failed assertion", Blockers: []kanban.ReworkItem{{ID: fmt.Sprintf("R%d-01", i), Text: fmt.Sprintf("defect %d", i)}}, GuardProfile: &p}
		if _, e := core.MoveCard(ctx, actor, card.ID, kanban.MoveCardInput{ColumnID: flow.dev, ReturnReason: "defect", FailedReview: &r}); e != nil {
			t.Fatal(e)
		}
		snap, e := core.BoardSnapshot(ctx, board.ID)
		if e != nil {
			t.Fatal(e)
		}
		job, ok := d.pickDispatchJob([]dispatchBoard{{snapshot: snap, flow: flow}}, req, nil, nil)
		if i < 4 {
			if ok {
				t.Fatalf("guard entered early at %d", i)
			}
			if _, e = core.MoveCard(ctx, human, card.ID, kanban.MoveCardInput{ColumnID: flow.review}); e != nil {
				t.Fatal(e)
			}
			continue
		}
		if !ok || !job.guard {
			t.Fatal("fourth failure didn't produce a guard job")
		}
		d.host = func(ctx context.Context, profile dispatchProfile, dir, prompt string, readOnly bool, session dispatchSession) (dispatchReply, error) {
			if !readOnly || profile.Host != p.Host || profile.Model != p.Model || profile.Effort != p.Effort || !session.guardReceipt || !strings.Contains(prompt, "Independent scheduler guard") {
				t.Fatal("wrong isolated guard invocation", profile)
			}
			payload := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_result","arguments":{"action":"inbox","reason":"No viable new diagnosis after four independent failures"}}}`)
			request, e := http.NewRequestWithContext(ctx, http.MethodPost, session.resultURL, bytes.NewReader(payload))
			if e != nil {
				return dispatchReply{}, e
			}
			request.Header.Set("Accept", "application/json, text/event-stream")
			request.Header.Set("Content-Type", "application/json")
			response, e := http.DefaultClient.Do(request)
			if e != nil {
				return dispatchReply{}, e
			}
			defer response.Body.Close()
			var body map[string]any
			if e = json.NewDecoder(response.Body).Decode(&body); e != nil {
				return dispatchReply{}, e
			}
			if _, ok := session.resultTool.Accepted(); !ok {
				t.Fatalf("scoped MCP receipt rejected: %+v", body)
			}
			return dispatchReply{}, nil
		}
		if e = d.handle(ctx, job, nil); e != nil {
			t.Fatal(e)
		}
		got, e := core.GetCardDetail(ctx, card.ID)
		if e != nil || got.ColumnID != flow.inbox || got.ClaimActive || got.ReviewLoop.Total != 4 || got.ReviewLoop.Decision.Action != "inbox" {
			t.Fatalf("guard outcome %+v %v", got, e)
		}
	}
}
