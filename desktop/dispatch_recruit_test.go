package desktop

import (
	"context"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

// TestDesktopDispatchRecruitWakesWorker verifies a roster-only event wakes a running,
// busy scheduler. The fallback timer is one hour so polling cannot explain success.
func TestDesktopDispatchRecruitWakesWorker(t *testing.T) {
	t.Run("different role can only take unbound work", func(t *testing.T) { testDesktopDispatchRecruitWakesWorker(t, false) })
	t.Run("same role prefers higher priority bound work", func(t *testing.T) { testDesktopDispatchRecruitWakesWorker(t, true) })
}

func testDesktopDispatchRecruitWakesWorker(t *testing.T, sameRole bool) {
	t.Helper()
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	old := board.Engineers[0]
	roleID := old.RoleID
	if !sameRole {
		// Leave a cultivated role outside the roster so its ID differs
		// from the newly recruited member slot.
		if _, err := core.CultivateEngineer(ctx, human, kanban.EngineerInput{Name: "Unrecruited", Kind: kanban.EngineerDev, Prompt: "Develop"}); err != nil {
			t.Fatal(err)
		}
		role, err := core.CultivateEngineer(ctx, human, kanban.EngineerInput{Name: "New developer", Kind: kanban.EngineerDev, Prompt: "Develop"})
		if err != nil {
			t.Fatal(err)
		}
		roleID = role.ID
	}
	bound := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Already assigned", ColumnID: flow.dev, EngineerID: old.ID, Priority: 3})
	free := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Available work", ColumnID: flow.dev, Priority: 1})
	protected := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Bound to old slot", ColumnID: flow.dev, EngineerID: old.ID, Priority: 2})
	type formalStart struct {
		profile dispatchProfile
	}
	formal := make(chan formalStart, 4)
	oldProfile, newProfile := testDispatchProfile("codex"), testDispatchProfile("claude")
	if sameRole {
		newProfile = oldProfile
	}
	run := dispatchRun{
		core: core, sessions: t.TempDir(), refreshEvery: time.Hour,
		config:    dispatchConfig{Profiles: map[int64]dispatchProfile{old.RoleID: oldProfile, roleID: newProfile}},
		installed: testInstalledHosts,
		update:    func(_ int64, _ engineerStatus) {},
		host: func(ctx context.Context, p dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			if strings.Contains(prompt, "Outcome must be keywords.") {
				return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
			}
			if readOnly {
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			}
			formal <- formalStart{profile: p}
			<-ctx.Done()
			return dispatchReply{}, ctx.Err()
		},
	}
	startDispatchRunFixture(t, &run)
	expectStart := func(want dispatchProfile) {
		t.Helper()
		select {
		case got := <-formal:
			if got.profile != want {
				t.Fatalf("profile = %+v, want %+v", got.profile, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("worker was not started promptly")
		}
	}
	expectStart(oldProfile)
	if got := mustCard(t, core, bound.ID); !got.ClaimActive || got.ClaimEngineerID != old.ID {
		t.Fatalf("original worker's lease is missing: %+v", got.Card)
	}
	team, err := core.RecruitEngineer(ctx, human, board.ID, roleID, "New slot")
	if err != nil {
		t.Fatal(err)
	}
	var memberID int64
	for _, e := range team {
		if e.RoleID == roleID && e.ID != old.ID {
			memberID = e.ID
		}
	}
	if memberID == 0 || memberID == roleID {
		t.Fatalf("fixture requires a distinct nonzero member slot (slot=%d role=%d)", memberID, roleID)
	}
	expectStart(newProfile)
	want, notPicked := free.ID, protected.ID
	if sameRole {
		want, notPicked = protected.ID, free.ID
	}
	if got := mustCard(t, core, want); !got.ClaimActive || got.ClaimEngineerID != memberID {
		t.Fatalf("new slot did not claim the expected task: %+v", got.Card)
	}
	if got := mustCard(t, core, notPicked); got.ClaimActive {
		t.Fatal("new slot incorrectly selected another task")
	}
	if got := mustCard(t, core, bound.ID); !got.ClaimActive || got.ClaimEngineerID != old.ID {
		t.Fatal("recruitment interrupted original worker")
	}
}
