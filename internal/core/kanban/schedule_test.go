package kanban_test

import (
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/kanbantest"
	"slate-kanban/internal/core/kanban/stores/kanbandb"
	"testing"
	"time"
)

func TestSchedulesPersistAndRequireAgent(t *testing.T) {
	raw := kanbantest.NewRawDB(t)
	core := kanban.NewCore(kanbandb.NewDB(raw).AutoMigrate(true), kanban.WithSchedules(raw))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Schedules", Template: "dev"})
	in := kanban.ScheduleInput{Name: "Daily check", Expression: "0 9 * * *", Timezone: "Asia/Shanghai", BoardID: board.ID, Title: "Review project", Enabled: true}
	if _, err = core.SaveSchedule(t.Context(), testActor, 0, in); err == nil {
		t.Fatal("human write allowed")
	}
	row, err := core.SaveSchedule(t.Context(), testAgent, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	if !row.NextRun.After(time.Now()) {
		t.Fatal("missing next run")
	}
	in.Expression = "bad"
	if _, err = core.SaveSchedule(t.Context(), testAgent, row.ID, in); err == nil {
		t.Fatal("invalid expression accepted")
	}
	in.Expression = "0 9 * * *"
	in.RunAt = time.Now().Add(time.Hour).Truncate(time.Minute).Format(time.RFC3339)
	if _, err = core.SaveSchedule(t.Context(), testAgent, row.ID, in); err == nil {
		t.Fatal("both schedule kinds accepted")
	}
	in.Expression = ""
	in.RunAt = time.Now().Add(-time.Hour).Truncate(time.Minute).Format(time.RFC3339)
	if _, err = core.SaveSchedule(t.Context(), testAgent, row.ID, in); err == nil {
		t.Fatal("past one-time date accepted")
	}
	in.Expression = "0 9 * * *"
	in.RunAt = ""
	in.Enabled = false
	if _, err = core.SaveSchedule(t.Context(), testAgent, row.ID, in); err != nil {
		t.Fatal(err)
	}
	restored := kanban.NewCore(kanbandb.NewDB(raw), kanban.WithSchedules(raw))
	rows, err := restored.ListSchedules(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Enabled || !rows[0].NextRun.IsZero() {
		t.Fatalf("%+v %v", rows, err)
	}
}

func TestScheduleFiresOnceIntoHumanReview(t *testing.T) {
	raw := kanbantest.NewRawDB(t)
	core := kanban.NewCore(kanbandb.NewDB(raw).AutoMigrate(true), kanban.WithSchedules(raw))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Timer", Template: "dev"})
	row, err := core.SaveSchedule(t.Context(), testAgent, 0, kanban.ScheduleInput{Name: "Check", Title: "Scheduled review", BoardID: board.ID, Expression: "* * * * *", Timezone: "UTC", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = raw.Model(&kanban.ScheduledTask{}).Where("id = ?", row.ID).Update("next_run", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	// Add a one-time task, then simulate its due time arriving while the
	// service was stopped. The same Cron tick should handle both kinds.
	at := time.Now().Add(time.Minute).Truncate(time.Minute)
	once, err := core.SaveSchedule(t.Context(), testAgent, 0, kanban.ScheduleInput{Name: "Once", Title: "One-time review", BoardID: board.ID, RunAt: at.Format(time.RFC3339), Timezone: "UTC", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if !once.NextRun.Equal(at) {
		t.Fatalf("once next: %v, want %v", once.NextRun, at)
	}
	if err = raw.Model(&kanban.ScheduledTask{}).Where("id = ?", once.ID).Update("next_run", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(65 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := core.ScheduleRuns(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) >= 2 && runs[0].Status == "triggered" && runs[1].Status == "triggered" {
			if len(runs) != 2 {
				t.Fatalf("unexpected duplicate runs: %+v", runs)
			}
			seen := map[int64]bool{}
			for _, run := range runs {
				if seen[run.ScheduleID] || run.Error != "" || run.CardID == 0 {
					t.Fatalf("%+v", runs)
				}
				seen[run.ScheduleID] = true
				var card kanban.Card
				if err = raw.First(&card, run.CardID).Error; err != nil {
					t.Fatal(err)
				}
				if !card.HumanOnly {
					t.Fatal("scheduled task bypassed human review")
				}
			}
			restored := kanban.NewCore(kanbandb.NewDB(raw), kanban.WithSchedules(raw))
			rows, err := restored.ListSchedules(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range rows {
				if r.ID == once.ID && (r.Enabled || !r.NextRun.IsZero() || r.FiredAt == nil) {
					t.Fatalf("one-time schedule still runnable: %+v", r)
				}
				if r.ID == row.ID && (!r.Enabled || r.NextRun.IsZero()) {
					t.Fatalf("recurring schedule stopped: %+v", r)
				}
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("cron did not create task")
}

func TestHumanScheduleControls(t *testing.T) {
	raw := kanbantest.NewRawDB(t)
	core := kanban.NewCore(kanbandb.NewDB(raw).AutoMigrate(true), kanban.WithSchedules(raw))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Schedule Controls", Template: "dev"})
	in := kanban.ScheduleInput{Name: "Recurring", Title: "Review", BoardID: board.ID, Expression: "0 9 * * *", Timezone: "Asia/Shanghai", Enabled: true}
	row, err := core.SaveSchedule(t.Context(), testAgent, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.SaveSchedule(t.Context(), testActor, row.ID, in); err == nil {
		t.Fatal("human can change schedule content")
	}
	paused, err := core.SetScheduleEnabled(t.Context(), testActor, row.ID, false)
	if err != nil || paused.Enabled || !paused.NextRun.IsZero() || paused.Title != row.Title || paused.Expression != row.Expression {
		t.Fatalf("pause: %+v %v", paused, err)
	}
	resumed, err := core.SetScheduleEnabled(t.Context(), testActor, row.ID, true)
	if err != nil || !resumed.Enabled || !resumed.NextRun.After(time.Now()) || resumed.Expression != row.Expression {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	in.Expression = ""
	in.RunAt = time.Now().Add(-time.Hour).Truncate(time.Minute).Format(time.RFC3339)
	in.Enabled = false
	once, err := core.SaveSchedule(t.Context(), testAgent, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.SetScheduleEnabled(t.Context(), testActor, once.ID, true); err == nil {
		t.Fatal("expired once re-enabled")
	}
	// Old run records (without name/timezone) and their generated card survive deletion.
	card, err := core.CreateCard(t.Context(), testActor, board.ID, kanban.CreateCardInput{Title: "Existing output"})
	if err != nil {
		t.Fatal(err)
	}
	run := kanban.ScheduleRun{ScheduleID: row.ID, CardID: card.ID, RanAt: time.Now()}
	if err = raw.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	if err = core.DeleteSchedule(t.Context(), testActor, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = core.SetScheduleEnabled(t.Context(), testActor, row.ID, true); err == nil {
		t.Fatal("deleted schedule still writable")
	}
	rows, err := core.ListSchedules(t.Context())
	if err != nil || len(rows) != 1 || rows[0].ID != once.ID {
		t.Fatalf("remaining: %+v %v", rows, err)
	}
	runs, err := core.ScheduleRuns(t.Context())
	if err != nil || len(runs) != 1 || runs[0].ScheduleName != row.Name || runs[0].Timezone != row.Timezone || runs[0].CardID != card.ID {
		t.Fatalf("history: %+v %v", runs, err)
	}
	var existing kanban.Card
	if err = raw.First(&existing, card.ID).Error; err != nil {
		t.Fatal(err)
	}
}
