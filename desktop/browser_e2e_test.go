package desktop

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"slate-kanban/internal/app"
	"slate-kanban/internal/core/kanban"
)

// TestBrowserDesktopService is an isolated process fixture for Playwright.
// It uses the production HTTP handlers, desktop bridges, scheduler and CLI
// runner. The only substituted dependency is a local deterministic CLI.
func TestBrowserDesktopService(t *testing.T) {
	root := os.Getenv("SLATE_DESKTOP_E2E_ROOT")
	if root == "" {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil || filepath.Clean(home) != filepath.Join(root, "home") {
		t.Fatal("browser fixture requires an isolated HOME")
	}
	if _, err := os.Stat(filepath.Join(root, ".slate-browser-fixture")); err != nil {
		t.Fatal("browser fixture requires a temporary ownership marker")
	}
	port, err := strconv.Atoi(os.Getenv("SLATE_DESKTOP_E2E_PORT"))
	if err != nil || port <= 0 {
		t.Fatal("browser fixture requires an explicit port")
	}
	cfg, closeConfig, err := loadConfig("0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	defer closeConfig()
	cfg.Server.HTTP.Host, cfg.Server.HTTP.Port = "127.0.0.1", port
	// Most dispatch scenarios start from an already configured desktop.
	onboarding := os.Getenv("SLATE_DESKTOP_E2E_SETUP") == "1"
	if !onboarding {
		if err := saveDispatchConfig(filepath.Join(cfg.Runtime.ConfigDir, "desktop-dispatch.json"), dispatchConfig{Profiles: map[int64]dispatchProfile{}}); err != nil {
			t.Fatal(err)
		}
	}
	// Playwright uses en-US and English assertions; a schedulable card may
	// start before the native window language observer posts its first update.
	if err := os.WriteFile(filepath.Join(cfg.Runtime.ConfigDir, "desktop-language"), []byte("en"), 0o600); err != nil {
		t.Fatal(err)
	}
	lang := newDesktopLanguage(cfg.Runtime.ConfigDir)
	s, err := startService(cfg, app.BuildInfo{Version: "0.0.1"}, lang, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	}()
	if s.connection.port != port {
		t.Fatal("browser fixture port is already in use")
	}
	// Use exactly the bridge injection methods used by the native window;
	// no test-only API routes are added to the product.
	js := s.dispatch.script(s.url) + ";\n" + s.chat.script(s.url) + ";\n" + lang.script(s.url)
	if onboarding {
		js += ";\n" + s.connection.script(s.url)
	}
	if err := os.WriteFile(filepath.Join(root, "connection.js"), []byte(s.connection.script(s.url)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bridge.js"), []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	if onboarding {
		fmt.Println("SLATE_BROWSER_READY")
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		return
	}
	// Seed an approved local JSON recipe through Core, so the browser test
	// exercises the actual REST endpoints and persisted business validation.
	core := s.dispatch.core.(kanban.Core)
	project := filepath.Join(root, "schedule-project")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "report.json"), []byte(`{"ready":true,"report":"Fixture daily report"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	human := kanban.Actor{Kind: kanban.ActorHuman, Name: "fixture-human"}
	agent := kanban.Actor{Kind: kanban.ActorAgent, Name: "fixture-agent"}
	board, err := core.CreateBoard(t.Context(), human, kanban.CreateBoardInput{Name: "Schedule browser fixture", Slug: "E2ESCHED", Template: "simple", ProjectPath: project})
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := core.ProposeScheduleRecipe(t.Context(), agent, kanban.ScheduleRecipeInput{BoardID: board.ID, Name: "Fixture report definition", Kind: "function", Function: "json_file", Source: "report.json", Contract: kanban.ScheduleContract{TrueField: "ready", RequiredFields: []string{"report"}, ReportField: "report"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.ApproveScheduleRecipe(t.Context(), human, recipe.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = core.SaveSchedule(t.Context(), agent, 0, kanban.ScheduleInput{Name: "Fixture scheduled report", Title: "Fixture report", BoardID: board.ID, Timezone: "UTC", RunAt: time.Now().Add(24 * time.Hour).Truncate(time.Minute).Format(time.RFC3339), Mode: "function", RecipeID: recipe.ID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	fmt.Println("SLATE_BROWSER_READY")
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
}
