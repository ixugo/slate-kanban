package kanban

import (
	"testing"
	"time"
)

// TestDispatchReasons 对照真实角色、绑定、退避和不同来源的状态，不把退避标记当成已派发。
func TestDispatchReasons(t *testing.T) {
	s := &Snapshot{BoardDetail: &BoardDetail{Board: &Board{Engineers: []*Engineer{{ID: 1, Kind: EngineerDev}}}, Columns: []*Column{{ID: 1, WorkflowStage: "todo"}, {ID: 2, WorkflowStage: "review"}}}}
	for i := int64(1); i <= 8; i++ {
		s.Cards = append(s.Cards, &CardView{Card: &Card{ID: i, ColumnID: 1, Version: 1}})
	}
	s.Cards[0].ClaimActive = true
	s.Cards[0].ClaimEngineerID = 1
	s.Cards[1].ColumnID = 2
	s.Cards[2].HumanOnly = true
	s.Cards[3].Waiting = true
	s.Cards[4].EngineerID = 1
	s.Cards[5].EngineerID = 9
	p := DispatchCapacity{Ready: map[int64]bool{1: true}, Valid: true, Blocked: map[int64]int64{7: 1}, Reserved: map[int64]bool{8: true}}
	r := DispatchReport{Desktop: "online", MCP: "online"}
	r.collect(s, p, time.Now())
	for i, want := range []string{"claimed", "no_worker", "human", "waiting", "busy", "no_worker", "backoff", "assigned"} {
		if r.Queue[i].Reason != want {
			t.Fatalf("%d: %+v", i, r)
		}
	}
	if r.Eligible != 0 {
		t.Fatal(r)
	}
}

// TestDispatchClock 证明查看状态不改变时间，过期后重新报告可以恢复。
func TestDispatchClock(t *testing.T) {
	now := time.Now()
	if state, _ := pulseState(now, now.Add(dispatchTTL)); state != "expired" {
		t.Fatal(state)
	}
	if state, _ := pulseState(now, now); state != "online" {
		t.Fatal(state)
	}
}
