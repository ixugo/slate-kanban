package kanban_test

import (
	"fmt"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/kanbantest"
	"slate-kanban/internal/core/kanban/stores/kanbandb"
)

func waitScheduleRun(t *testing.T, c kanban.Core, id int64, states ...string) *kanban.ScheduleRunDetail {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		d, err := c.GetScheduleRun(t.Context(), testActor, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, state := range states {
			if d.Status == state {
				return d
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	d, _ := c.GetScheduleRun(t.Context(), testActor, id)
	t.Fatalf("run %d did not reach %v: %+v", id, states, d)
	return nil
}

func TestScheduleV2VerifiedFunctionAndManualRun(t *testing.T) {
	raw := kanbantest.NewRawDB(t)
	core := kanban.NewCore(kanbandb.NewDB(raw).AutoMigrate(true), kanban.WithSchedules(raw))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	project := t.TempDir()
	path := filepath.Join(project, "report.json")
	if err = os.WriteFile(path, []byte(`{"ready":true,"report":"Daily report","items":["a"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Schedule V2", Template: "dev", ProjectPath: project})
	input := kanban.ScheduleRecipeInput{BoardID: board.ID, Name: "Report", Kind: "function", Function: "json_file", Source: "report.json", Contract: kanban.ScheduleContract{TrueField: "ready", RequiredFields: []string{"report"}, ReportField: "report"}}
	recipe, err := core.ProposeScheduleRecipe(t.Context(), testAgent, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), testAgent, recipe.ID); err == nil {
		t.Fatal("agent approved its own definition")
	}
	planInput := kanban.ScheduleInput{Name: "Run", Title: "Review", BoardID: board.ID, Timezone: "UTC", RunAt: time.Now().Add(time.Hour).Truncate(time.Minute).Format(time.RFC3339), Mode: "function", RecipeID: recipe.ID, Enabled: true}
	if _, err = core.SaveSchedule(t.Context(), testAgent, 0, planInput); err == nil {
		t.Fatal("unapproved recipe enabled")
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), testActor, recipe.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := core.SaveSchedule(t.Context(), testAgent, 0, planInput)
	if err != nil {
		t.Fatal(err)
	}
	run, err := core.ManualScheduleRun(t.Context(), testActor, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := waitScheduleRun(t, core, run.ID, "success")
	if d.Success == nil || !*d.Success || d.Report != "Daily report" || d.CardID != 0 || len(d.Attempts) != 1 || d.ValidationState != "passed" || d.DeliveryState != "stored" {
		t.Fatalf("%+v", d)
	}
	rows, _ := core.ListSchedules(t.Context())
	if !rows[0].NextRun.Equal(plan.NextRun) || rows[0].FiredAt != nil || !rows[0].Enabled {
		t.Fatal("manual run consumed schedule")
	}
	if err = os.WriteFile(path, []byte(`{"ready":false,"report":"Daily report"}`), 0600); err != nil {
		t.Fatal(err)
	}
	bad, err := core.ManualScheduleRun(t.Context(), testActor, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	failed := waitScheduleRun(t, core, bad.ID, "failed")
	if failed.Success == nil || *failed.Success || failed.ExecutionState != "completed" || failed.ValidationState != "failed" || failed.Report != "" {
		t.Fatalf("false success: %+v", failed)
	}
	if _, err = core.GetScheduleRun(t.Context(), testAgent, bad.ID); err == nil {
		t.Fatal("unassigned agent can inspect run")
	}
}

func TestScheduleV2RepairPreservesOriginalFailure(t *testing.T) {
	t.Run("verified promotion", func(t *testing.T) { exerciseRepair(t, false) })
	t.Run("failed replay retains old recipe", func(t *testing.T) { exerciseRepair(t, true) })
}

func exerciseRepair(t *testing.T, failReplay bool) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 required")
	}
	raw := kanbantest.NewRawDB(t)
	store := kanbandb.NewDB(raw).AutoMigrate(true)
	core := kanban.NewCore(store, kanban.WithSchedules(raw))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	defer func() {
		if !stopped {
			stop()
		}
	}()
	project := t.TempDir()
	old := `import json
print(json.dumps({"success":True,"report":"incomplete","data":{"ready":False}}))
`
	fixed := `import json
from pathlib import Path
data = json.loads(Path("report.json").read_text())
print(json.dumps({"success":data["ready"],"report":data["summary"],"data":data}))
`
	source := filepath.Join(project, "report.json")
	if err = os.WriteFile(source, []byte(`{"ready":true,"summary":"verified report"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(project, "report.py"), []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Repair V2", Template: "dev", ProjectPath: project})
	input := kanban.ScheduleRecipeInput{BoardID: board.ID, Name: "Report", Kind: "script", ScriptPath: "report.py", Contract: kanban.ScheduleContract{TrueField: "ready"}, AllowRepair: true, MaxAttempts: 1, TimeoutSeconds: 10}
	recipe, err := core.ProposeScheduleRecipe(t.Context(), testAgent, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), testActor, recipe.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := core.SaveSchedule(t.Context(), testAgent, 0, kanban.ScheduleInput{Name: "Daily", Title: "Report", BoardID: board.ID, Timezone: "UTC", Expression: "0 9 * * *", Mode: "script", RecipeID: recipe.ID, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	// Stop and make one occurrence due. Startup must enqueue it, not lose it.
	stop()
	stopped = true
	if err = raw.Model(&kanban.ScheduledTask{}).Where("id = ?", plan.ID).Update("next_run", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	core = kanban.NewCore(store, kanban.WithSchedules(raw))
	stop2, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer stop2()
	rows, err := core.ScheduleRuns(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatalf("no durable run: %v %+v", err, rows)
	}
	run := waitScheduleRun(t, core, rows[0].ID, "repairing")
	if run.Success == nil || *run.Success || run.RepairCardID == 0 || len(run.Attempts) != 1 {
		t.Fatalf("%+v", run)
	}
	if _, err = core.ClaimCard(t.Context(), testAgent, run.RepairCardID, kanban.ClaimCardInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err = core.GetScheduleRun(t.Context(), testAgent, run.ID); err != nil {
		t.Fatal(err)
	}
	input.RepairRunID = run.ID
	input.CandidateSource = fixed
	invalid := input
	invalid.Contract.TrueField = "other"
	if _, err = core.ProposeScheduleRecipe(t.Context(), testAgent, invalid); err == nil {
		t.Fatal("repair changed acceptance contract")
	}
	candidate, err := core.ProposeScheduleRecipe(t.Context(), testAgent, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.ApplyScheduleRepair(t.Context(), testActor, run.ID, candidate.ID); err == nil {
		t.Fatal("unapproved candidate applied")
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), testActor, candidate.ID); err != nil {
		t.Fatal(err)
	}
	tested, err := core.TestScheduleRecipe(t.Context(), testActor, candidate.ID)
	if err != nil || tested.TestPassed == nil || !*tested.TestPassed {
		t.Fatalf("candidate verification: %+v %v", tested, err)
	}
	if failReplay {
		if err = os.WriteFile(source, []byte(`{"ready":false,"summary":"incomplete report"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = core.ApplyScheduleRepair(t.Context(), testActor, run.ID, candidate.ID); err != nil {
		t.Fatal(err)
	}
	if failReplay {
		done := waitScheduleRun(t, core, run.ID, "failed")
		plans, _ := core.ListSchedules(t.Context())
		if done.Success == nil || *done.Success || len(done.Attempts) != 2 || plans[0].RecipeID != recipe.ID || plans[0].Enabled || !plans[0].CircuitOpen {
			t.Fatalf("failed candidate published: run=%+v plan=%+v", done, plans[0])
		}
		return
	}
	done := waitScheduleRun(t, core, run.ID, "repaired")
	if done.Success == nil || !*done.Success || !done.Repaired || len(done.Attempts) != 2 || done.Attempts[0].Success == nil || *done.Attempts[0].Success || done.Attempts[1].Success == nil || !*done.Attempts[1].Success || done.Report != "verified report" {
		t.Fatalf("lost audit evidence: %+v", done)
	}
	plans, _ := core.ListSchedules(t.Context())
	if plans[0].RecipeID != candidate.ID {
		t.Fatal("fixed version not activated")
	}
	// The original project file is not silently overwritten by a candidate.
	content, _ := os.ReadFile(filepath.Join(project, "report.py"))
	if string(content) != old {
		t.Fatal("project file overwritten")
	}
}

func TestScheduleV2CircuitBreakerAndLegacyMigration(t *testing.T) {
	raw := kanbantest.NewRawDB(t)
	store := kanbandb.NewDB(raw).AutoMigrate(true)
	core := kanban.NewCore(store, kanban.WithSchedules(raw))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	if err = os.WriteFile(filepath.Join(project, "data.json"), []byte(`{"ok":false,"summary":"Incomplete"}`), 0600); err != nil {
		t.Fatal(err)
	}
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Circuit", Template: "dev", ProjectPath: project})
	recipe, err := core.ProposeScheduleRecipe(t.Context(), testAgent, kanban.ScheduleRecipeInput{BoardID: board.ID, Name: "Report", Kind: "function", Function: "json_file", Source: "data.json", Contract: kanban.ScheduleContract{TrueField: "ok", ReportField: "summary"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), testActor, recipe.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := core.SaveSchedule(t.Context(), testAgent, 0, kanban.ScheduleInput{Name: "Run", Title: "Report", BoardID: board.ID, Mode: "function", RecipeID: recipe.ID, Timezone: "UTC", Expression: "0 9 * * *", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	// Historical rows from v0.3.1 were only triggers, not verified successes.
	legacy := kanban.ScheduleRun{ScheduleID: plan.ID, CardID: 999, RanAt: time.Now()}
	if err = raw.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		stop()
		if err = raw.Model(&kanban.ScheduledTask{}).Where("id = ?", plan.ID).Update("next_run", time.Now().Add(-time.Duration(i+1)*time.Minute)).Error; err != nil {
			t.Fatal(err)
		}
		core = kanban.NewCore(store, kanban.WithSchedules(raw))
		stop, err = core.StartSchedules()
		if err != nil {
			t.Fatal(err)
		}
		runs, err := core.ScheduleRuns(t.Context())
		if err != nil || len(runs) != i+2 {
			t.Fatalf("%v %+v", err, runs)
		}
		got := waitScheduleRun(t, core, runs[0].ID, "failed")
		if got.Success == nil || *got.Success {
			t.Fatal("failed run not recorded")
		}
	}
	defer stop()
	rows, _ := core.ListSchedules(t.Context())
	if rows[0].Enabled || !rows[0].CircuitOpen || rows[0].ConsecutiveFailures != 3 {
		t.Fatalf("circuit not opened: %+v", rows[0])
	}
	old, err := core.GetScheduleRun(t.Context(), testActor, legacy.ID)
	if err != nil || old.Status != "legacy" || old.Success != nil {
		t.Fatalf("old trigger marked success: %+v %v", old, err)
	}
	resumed, err := core.SetScheduleEnabled(t.Context(), testActor, plan.ID, true)
	if err != nil || resumed.CircuitOpen || resumed.ConsecutiveFailures != 0 {
		t.Fatalf("explicit resume failed %+v %v", resumed, err)
	}
}

type localScheduleTransport struct {
	server *httptest.Server
	calls  *atomic.Int32
}

func (tr localScheduleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.calls.Add(1)
	if req.URL.String() != "https://example.com/report" {
		return nil, fmt.Errorf("unexpected source")
	}
	local, err := http.NewRequestWithContext(req.Context(), http.MethodGet, tr.server.URL, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultTransport.RoundTrip(local)
}
func TestScheduleV2RetryLocalHTTPFixture(t *testing.T) {
	var calls atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Load() == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("{}"))
			return
		}
		_, _ = w.Write([]byte(`{"ready":true,"summary":"Fixture report"}`))
	}))
	defer fixture.Close()
	raw := kanbantest.NewRawDB(t)
	store := kanbandb.NewDB(raw).AutoMigrate(true)
	client := &http.Client{Transport: localScheduleTransport{server: fixture, calls: &calls}}
	core := kanban.NewCore(store, kanban.WithSchedules(raw), kanban.WithScheduleHTTPClient(client))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Local fixture", Template: "dev"})
	recipe, err := core.ProposeScheduleRecipe(t.Context(), testAgent, kanban.ScheduleRecipeInput{BoardID: board.ID, Name: "Read report", Kind: "function", Function: "https_json", Source: "https://example.com/report", Contract: kanban.ScheduleContract{TrueField: "ready", ReportField: "summary"}, MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), testActor, recipe.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := core.SaveSchedule(t.Context(), testAgent, 0, kanban.ScheduleInput{Name: "Daily", Title: "Report", BoardID: board.ID, Mode: "function", RecipeID: recipe.ID, Timezone: "UTC", Expression: "0 9 * * *", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if err = raw.Model(&kanban.ScheduledTask{}).Where("id = ?", plan.ID).Update("next_run", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	core = kanban.NewCore(store, kanban.WithSchedules(raw), kanban.WithScheduleHTTPClient(client))
	stop, err = core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := core.ScheduleRuns(t.Context())
	if len(rows) != 1 {
		t.Fatal("missing run")
	}
	failed := waitScheduleRun(t, core, rows[0].ID, "retry_wait")
	if failed.Success != nil || failed.Attempts[0].Success == nil || *failed.Attempts[0].Success {
		t.Fatal("failed attempt or pending result wrong")
	}
	// Restart during backoff; the same run ID and attempt counter survive.
	stop()
	if err = raw.Model(&kanban.ScheduleRun{}).Where("id = ?", failed.ID).Update("next_attempt_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	core = kanban.NewCore(store, kanban.WithSchedules(raw), kanban.WithScheduleHTTPClient(client))
	stop, err = core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	success := waitScheduleRun(t, core, failed.ID, "success")
	if success.Report != "Fixture report" || len(success.Attempts) != 2 || calls.Load() != 2 || success.Success == nil || !*success.Success {
		t.Fatalf("unexpected retry result %+v, calls %d", success, calls.Load())
	}
	rows, _ = core.ScheduleRuns(t.Context())
	if len(rows) != 1 {
		t.Fatal("retry created duplicate run")
	}
}

func TestScheduleV2CancellationDoesNotQueueRepair(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 required")
	}
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "wait.py"), []byte("import time\ntime.sleep(30)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	raw := kanbantest.NewRawDB(t)
	core := kanban.NewCore(kanbandb.NewDB(raw).AutoMigrate(true), kanban.WithSchedules(raw))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Cancel", Template: "dev", ProjectPath: project})
	recipe, err := core.ProposeScheduleRecipe(t.Context(), testAgent, kanban.ScheduleRecipeInput{BoardID: board.ID, Name: "Slow script", Kind: "script", ScriptPath: "wait.py", TimeoutSeconds: 60, Contract: kanban.ScheduleContract{TrueField: "ready"}, AllowRepair: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), testActor, recipe.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := core.SaveSchedule(t.Context(), testAgent, 0, kanban.ScheduleInput{Name: "Run", Title: "Slow", BoardID: board.ID, Mode: "script", RecipeID: recipe.ID, Expression: "0 9 * * *", Timezone: "UTC", Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	run, err := core.ManualScheduleRun(t.Context(), testActor, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitScheduleRun(t, core, run.ID, "running")
	if err = core.CancelScheduleRun(t.Context(), testActor, run.ID); err != nil {
		t.Fatal(err)
	}
	cancelled := waitScheduleRun(t, core, run.ID, "cancelled")
	if cancelled.Success != nil || cancelled.RepairCardID != 0 {
		t.Fatalf("cancel incorrectly completed %+v", cancelled)
	}
}

func TestScheduleV2AgentCardDoneIsNotBusinessSuccess(t *testing.T) {
	raw := kanbantest.NewRawDB(t)
	store := kanbandb.NewDB(raw).AutoMigrate(true)
	core := kanban.NewCore(store, kanban.WithSchedules(raw))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	project := t.TempDir()
	if err = os.WriteFile(filepath.Join(project, "report.json"), []byte(`{"ready":false,"summary":"Not ready"}`), 0600); err != nil {
		t.Fatal(err)
	}
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Agent verification", Template: "dev", ProjectPath: project})
	recipe, err := core.ProposeScheduleRecipe(t.Context(), testAgent, kanban.ScheduleRecipeInput{BoardID: board.ID, Name: "Agent report", Kind: "agent", Function: "json_file", Source: "report.json", Contract: kanban.ScheduleContract{TrueField: "ready", ReportField: "summary"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), testActor, recipe.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := core.SaveSchedule(t.Context(), testAgent, 0, kanban.ScheduleInput{BoardID: board.ID, Name: "Agent schedule", Title: "Agent report", Mode: "agent", RecipeID: recipe.ID, Expression: "0 9 * * *", Timezone: "UTC", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	stop = nil
	if err = raw.Model(&kanban.ScheduledTask{}).Where("id = ?", plan.ID).Update("next_run", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	core = kanban.NewCore(store, kanban.WithSchedules(raw))
	stop, err = core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	runs, err := core.ScheduleRuns(t.Context())
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %+v %v", runs, err)
	}
	run := waitScheduleRun(t, core, runs[0].ID, "awaiting_agent")
	if run.CardID == 0 || run.Success != nil {
		t.Fatalf("unexpected Agent state: %+v", run)
	}
	var doneColumn int64
	for _, col := range board.Columns {
		if col.IsDone {
			doneColumn = col.ID
			break
		}
	}
	if doneColumn == 0 {
		t.Fatal("done column missing")
	}
	if _, err = core.MoveCard(t.Context(), testActor, run.CardID, kanban.MoveCardInput{ColumnID: doneColumn}); err != nil {
		t.Fatal(err)
	}
	failed := waitScheduleRun(t, core, run.ID, "failed")
	if failed.Success == nil || *failed.Success || failed.ValidationState != "failed" || len(failed.Attempts) != 2 {
		t.Fatalf("card completion incorrectly verified: %+v", failed)
	}
}

// Pause a recurring agent run after it has been claimed but before its card
// has been created. The old implementation only cancelled queued/linked runs
// and would create an automatically dispatchable card after the pause.
func TestSchedulePauseDuringAgentPreparationDoesNotCreateCard(t *testing.T) {
	raw := kanbantest.NewRawDB(t)
	store := kanbandb.NewDB(raw).AutoMigrate(true)
	core := kanban.NewCore(store, kanban.WithSchedules(raw))
	stop, err := core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	if err = os.WriteFile(filepath.Join(project, "report.json"), []byte(`{"ready":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	board := mustCreateBoard(t, core, kanban.CreateBoardInput{Name: "Pause fixture", Template: "dev", ProjectPath: project})
	recipe, err := core.ProposeScheduleRecipe(t.Context(), testAgent, kanban.ScheduleRecipeInput{BoardID: board.ID, Name: "Agent report", Kind: "agent", Function: "json_file", Source: "report.json", Contract: kanban.ScheduleContract{TrueField: "ready"}})
	if err != nil {
		stop()
		t.Fatal(err)
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), testActor, recipe.ID); err != nil {
		stop()
		t.Fatal(err)
	}
	plan, err := core.SaveSchedule(t.Context(), testAgent, 0, kanban.ScheduleInput{BoardID: board.ID, Name: "Pause run", Title: "Agent report", Mode: "agent", RecipeID: recipe.ID, Expression: "0 9 * * *", Timezone: "UTC", Enabled: true})
	stop()
	if err != nil {
		t.Fatal(err)
	}
	if err = raw.Model(&kanban.ScheduledTask{}).Where("id = ?", plan.ID).Update("next_run", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	var armed atomic.Bool
	armed.Store(true)
	if err = raw.Callback().Query().Before("gorm:query").Register("fixture_pause_agent_recipe", func(tx *gorm.DB) {
		if tx.Statement.Table == "schedule_recipes" && armed.CompareAndSwap(true, false) {
			close(entered)
			<-release
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer raw.Callback().Query().Remove("fixture_pause_agent_recipe")
	core = kanban.NewCore(store, kanban.WithSchedules(raw))
	stop, err = core.StartSchedules()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { unblock(); stop() }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("run did not reach preparation")
	}
	paused := make(chan error, 1)
	go func() { _, e := core.SetScheduleEnabled(t.Context(), testActor, plan.ID, false); paused <- e }()
	select {
	case err = <-paused:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pause blocked before card creation")
	}
	// Even if the user immediately resumes, this earlier run must stay invalid.
	if _, err = core.SetScheduleEnabled(t.Context(), testActor, plan.ID, true); err != nil {
		t.Fatal(err)
	}
	unblock()
	runs, err := core.ScheduleRuns(t.Context())
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs=%+v err=%v", runs, err)
	}
	run := waitScheduleRun(t, core, runs[0].ID, "cancelled")
	if run.CardID != 0 || run.Success != nil {
		t.Fatalf("paused run linked a card: %+v", run)
	}
	snap, err := core.BoardSnapshot(t.Context(), board.ID)
	if err != nil || len(snap.Cards) != 0 {
		t.Fatalf("paused run created a task: %+v err=%v", snap, err)
	}
}
