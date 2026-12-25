package desktop

import (
	"context"
	"errors"

	"encoding/json"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
	"testing"
	"uuid"
)

func TestDualReceiptDisjointAndRole(t *testing.T) {
	ask := []byte(`{"summary":"why?","result":{"outcome":"ask_peer"}}`)
	ans := []byte(`{"summary":"because","result":{"outcome":"answer_peer"}}`)
	if r, e := parseDispatchReceipt(ask, true, true); e != nil || r.Outcome != "ask_peer" {
		t.Fatalf("%+v %v", r, e)
	}
	if r, e := parseDispatchReceipt(ans, false, true); e != nil || r.Outcome != "answer_peer" {
		t.Fatalf("%+v %v", r, e)
	}
	for _, tc := range []struct {
		raw          []byte
		review, dual bool
	}{{ask, false, true}, {ans, true, true}, {ask, true, false}, {ans, false, false}, {[]byte(`{"summary":"why?","evidence":"fake","result":{"outcome":"ask_peer"}}`), true, true}} {
		if _, e := parseDispatchReceipt(tc.raw, tc.review, tc.dual); e == nil {
			t.Fatal("unexpected peer receipt acceptance")
		}
	}
	for _, review := range []bool{true, false} {
		if _, e := mcpapi.NewCompatibleResultTool(dualReceiptSchema(review), legacyStructuredReceiptSchema(review), func(_ context.Context, _ json.RawMessage) error { return nil }); e != nil {
			t.Fatal(e)
		}
	}
}
func TestDualLedgerNoBlindResend(t *testing.T) {
	s := dispatchSession{dir: t.TempDir(), dual: true}
	id := uuid.NewV4().String()
	r, e := beginDualTurn(s, id, "initial context")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := beginDualTurn(s, id, "duplicate"); !errors.Is(e, errDualTurnUncertain) {
		t.Fatal("pending mutated")
	}
	r.TurnID = uuid.NewV4().String()
	r.State = "accepted"
	if e = updateDualTurn(s, r); e != nil {
		t.Fatal(e)
	}
	r.State = "terminal"
	r.Terminal = "completed"
	if e = updateDualTurn(s, r); e != nil {
		t.Fatal(e)
	}
	r.State = "accepted"
	r.Terminal = ""
	if e = updateDualTurn(s, r); !errors.Is(e, errDualTurnUncertain) {
		t.Fatal("late event reopened terminal")
	}
	if _, e = beginDualTurn(s, uuid.NewV4().String(), "wrong thread"); !errors.Is(e, errDualTurnUncertain) {
		t.Fatal("thread swapped")
	}
	second, e := beginDualTurn(s, id, "new question only")
	if e != nil || second.Sequence != 2 || second.ClientID == r.ClientID {
		t.Fatalf("%+v %v", second, e)
	}
	s.reviewReceipt = true
	if _, e = lastDualTurn(s); !errors.Is(e, errDualTurnUncertain) {
		t.Fatal("role swapped")
	}
}

func TestDualProfileUsesCultivatedRoleNotSeat(t *testing.T) {
	team := []*kanban.Engineer{{ID: 101, RoleID: 10, Kind: kanban.EngineerDev}, {ID: 102, RoleID: 10, Kind: kanban.EngineerDev}, {ID: 103, RoleID: 11, Kind: kanban.EngineerReview}, {ID: 104, RoleID: 12, Kind: kanban.EngineerDev}}
	profiles := map[int64]dispatchProfile{10: {Host: "codex", Model: "fixture"}, 11: {Host: "codex", Model: "fixture"}}
	if !dualRoleTeam(t.Context(), team, profiles) {
		t.Fatal("recruited seats did not inherit role profile")
	}
	profiles[12] = dispatchProfile{Host: "claude", Model: "fixture"}
	if dualRoleTeam(t.Context(), team, profiles) {
		t.Fatal("mixed host incorrectly enabled")
	}
	delete(profiles, 12)
	profiles[11] = dispatchProfile{Host: "codex", Model: "fixture", Effort: "invalid-effort"}
	if dualRoleTeam(t.Context(), team, profiles) {
		t.Fatal("illegal reasoning effort incorrectly enabled")
	}
	delete(profiles, 11)
	if dualRoleTeam(t.Context(), team, profiles) {
		t.Fatal("missing reviewer incorrectly enabled")
	}
}
