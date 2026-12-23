package mcpapi_test

import (
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/kanbantest"
	"slate-kanban/internal/core/kanban/stores/kanbandb"
)

func TestScheduleSummaryAndEdit(t *testing.T) {
	raw := kanbantest.NewRawDB(t)
	core := kanban.NewCore(kanbandb.NewDB(raw).AutoMigrate(true), kanban.WithSchedules(raw), kanbantest.Resources(t))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	s := stackWithCore(t, core)
	b := s.seed(t, "DAILY")
	a := s.agent(t, "codex")
	type M = map[string]any
	created := ok(t, a, "save_schedule", M{"name": "daily", "board_id": b.ID, "title": "report", "description": "long instructions", "enabled": false, "expression": "0 8 * * *", "timezone": "UTC"}).Data
	listed := items(t, ok(t, a, "list_schedules", nil).Data, "schedules")
	if len(listed) != 1 || listed[0]["id"] != created["id"] || listed[0]["description"] != nil || created["description"] != nil {
		t.Fatal(listed, created)
	}
	detail := items(t, ok(t, a, "list_schedules", M{"id": created["id"]}).Data, "schedules")
	if len(detail) != 1 || detail[0]["description"] != "long instructions" || detail[0]["title"] != "report" {
		t.Fatal(detail)
	}
}
