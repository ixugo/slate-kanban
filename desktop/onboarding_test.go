package desktop

import (
	"slate-kanban/internal/core/kanban"
	"testing"
)

func TestOnboardingPersistsAndRejectsStaleChanges(t *testing.T) {
	core, human, board, _ := newDispatchTestBoard(t)
	dir := t.TempDir()
	var ids []int64
	for _, e := range board.Engineers {
		ids = append(ids, e.ID)
	}
	for _, name := range []string{"Nova", "Vega", "Argus"} {
		e, err := core.CultivateEngineer(t.Context(), human, kanban.EngineerInput{Name: name, Kind: kanban.EngineerDev, Prompt: "Test"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	d := newDesktopDispatch(core, dir, nil)
	defer d.close()
	cfg := d.config
	cfg.Setup = &setupProgress{Step: 1, IDs: ids}
	if err := d.applyConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := d.advanceSetup(t.Context(), setupAction{Step: 1}); err == nil {
		t.Fatal("model skipped")
	}
	p := dispatchProfile{Host: "codex", Model: "test-model"}
	first := setupAction{Step: 1, Profile: p}
	if err := d.advanceSetup(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if err := d.advanceSetup(t.Context(), first); err == nil {
		t.Fatal("stale step accepted")
	}
	saved, err := loadDispatchConfig(d.file)
	if err != nil || saved.Setup.Step != 2 || saved.Enabled || len(saved.Profiles) != 6 {
		t.Fatal(saved, err)
	}
	for _, id := range ids {
		if saved.Profiles[id] != p {
			t.Fatal(id)
		}
	}
	for _, a := range []setupAction{{Step: 2}, {Step: 3, Board: board.ID}, {Step: 4}, {Step: 5}} {
		if err := d.advanceSetup(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
	saved, err = loadDispatchConfig(d.file)
	if err != nil || saved.Setup != nil || saved.Enabled || len(saved.Profiles) != 6 {
		t.Fatal(saved, err)
	}
}
