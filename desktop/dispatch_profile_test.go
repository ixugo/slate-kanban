package desktop

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// TestDispatchProfileAvailability 验证工具、明确的模型和合法 effort 缺一不可，空 effort 沿用宿主默认。
func TestDispatchProfileAvailability(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile dispatchProfile
		valid   bool
		ready   bool
	}{
		{"empty", dispatchProfile{}, true, false},
		{"missing model", dispatchProfile{Host: "codex"}, true, false},
		{"invalid model", dispatchProfile{Host: "codex", Model: "--help"}, false, false},
		{"too long", dispatchProfile{Host: "pi", Model: strings.Repeat("a", dispatchModelMax+1)}, false, false},
		{"unknown tool", dispatchProfile{Host: "invalid", Model: "m"}, false, false},
		{"invalid effort", dispatchProfile{Host: "claude", Model: "opus", Effort: "ultra"}, false, false},
		{"missing tool", dispatchProfile{Host: "claude", Model: "opus"}, true, false},
		{"explicit default", dispatchProfile{Host: "codex", Model: "model"}, true, true},
		{"provider model", dispatchProfile{Host: "pi", Model: "provider/model:free", Effort: "high"}, true, true},
		{"omp auto", dispatchProfile{Host: "on-my-pi", Model: "provider/model", Effort: "auto"}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			installed := map[string]bool{"codex": true, "pi": true, "on-my-pi": true}
			if tc.profile.valid(ctx) != tc.valid || tc.profile.available(ctx, installed) != tc.ready {
				t.Fatalf("unexpected validity or availability for %+v", tc.profile)
			}
		})
	}
	if _, err := localDispatchHost(t.Context(), dispatchProfile{Host: "codex"}, t.TempDir(), "unused", true, dispatchSession{}); !errors.Is(err, errHostUnavailable) {
		t.Fatalf("missing model must be rejected before starting an executable: %v", err)
	}
}

// TestDispatchProfileModelEfforts 验证 Codex 模型目录有档位列表时，不能保存或启用宿主全局档位里但模型不支持的 effort。
func TestDispatchProfileModelEfforts(t *testing.T) {
	// Model discovery requires an installed host even when its catalog is on
	// disk. Supply a deterministic fake instead of relying on the runner.
	resetDispatchCatalogCache()
	t.Cleanup(resetDispatchCatalogCache)
	installFakeCodexCatalog(t, bundledLunaNoNone)
	dir := t.TempDir()
	cache := filepath.Join(dir, "models_cache.json")
	raw := `{"models":[{"slug":"gpt-5.6-luna","visibility":"list","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"}]}]}`
	if err := os.WriteFile(cache, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", dir)
	ctx := context.Background()
	installed := map[string]bool{"codex": true}
	luna := dispatchProfile{Host: "codex", Model: "gpt-5.6-luna", Effort: "none"}
	if luna.valid(ctx) || luna.available(ctx, installed) {
		t.Fatal("none 不在该模型档位内，应判定无效且不可用")
	}
	luna.Effort = "high"
	if !luna.valid(ctx) || !luna.available(ctx, installed) {
		t.Fatal("high 在模型档位内，应可用")
	}
	custom := dispatchProfile{Host: "codex", Model: "vendor/custom-model", Effort: "none"}
	if !custom.valid(ctx) || !custom.available(ctx, installed) {
		t.Fatal("目录外的自定义模型仍按工具档位校验，none 应合法")
	}
	installFakeClaude(t)
	core, _, board, _ := newDispatchTestBoard(t)
	d := newDesktopDispatch(core, t.TempDir(), nil)
	t.Cleanup(d.close)
	legacy := dispatchProfile{Host: "codex", Model: "gpt-5.6-luna", Effort: "none"}
	cfg := dispatchConfig{Profiles: map[int64]dispatchProfile{board.Engineers[0].ID: legacy}}
	if err := saveDispatchConfig(d.file, cfg); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.config = cfg
	d.mu.Unlock()
	state := d.state(ctx)
	if state.Status[board.Engineers[0].ID].Available {
		t.Fatal("已保存的非法 effort 在状态里应显示不可用")
	}
	bad := dispatchProfile{Host: "codex", Model: "gpt-5.6-luna", Effort: "none"}
	if err := d.setProfile(ctx, board.Engineers[0].ID, bad); dispatchSettingsCode(err) != "profile" {
		t.Fatalf("保存非法 effort 应被拒: %v", err)
	}
}

// TestDesktopDispatchLoadsLegacySettings 验证旧的宿主绑定可编辑，补选模型前不恢复旧的自动派发。
func TestDesktopDispatchLoadsLegacySettings(t *testing.T) {
	installFakeClaude(t)
	core, _, board, _ := newDispatchTestBoard(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "desktop-dispatch.json")
	id := board.Engineers[0].ID
	legacy, err := json.Marshal(struct {
		BoardID int64            `json:"board_id"`
		Hosts   map[int64]string `json:"hosts"`
		Enabled bool             `json:"enabled"`
	}{board.ID, map[int64]string{id: "claude"}, true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	d := newDesktopDispatch(core, dir, nil)
	t.Cleanup(d.close)
	state := d.state(t.Context())
	if state.Config.Enabled || d.cancel != nil || state.Status[id].Available || state.Config.Profiles[id] != (dispatchProfile{Host: "claude"}) {
		t.Fatalf("legacy settings started a default model: %+v", state.Config)
	}
	if err := d.toggle(t.Context(), true); dispatchSettingsCode(err) != "host" {
		t.Fatalf("missing model should prevent enabling: %v", err)
	}
	selected := dispatchProfile{Host: "claude", Model: "sonnet", Effort: "high"}
	if err := d.setProfile(t.Context(), id, selected); err != nil {
		t.Fatal(err)
	}
	if !d.state(t.Context()).Status[id].Available {
		t.Fatal("selected installed host and model should be available")
	}
	if err := d.toggle(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	// 退出应用保留启用状态，下次启动恢复全局调度和显式模型。
	d.close()
	restored := newDesktopDispatch(core, dir, nil)
	t.Cleanup(restored.close)
	state = restored.state(t.Context())
	if !state.Config.Enabled || restored.cancel == nil || state.Config.Profiles[id] != selected || !state.Status[id].Available {
		t.Fatalf("enabled engineer configuration was not restored: %+v", state.Config)
	}
	if err := restored.toggle(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if restored.cancel != nil || restored.done != nil {
		t.Fatal("stopping did not wait for the global dispatcher")
	}
	raw, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(raw), "board_id") || strings.Contains(string(raw), "\"hosts\"") {
		t.Fatalf("configuration still depends on a board: %s (%v)", raw, err)
	}
}

// TestDispatchModelCatalogs 验证模型选择器保留真实 ID、Codex 档位和多供应商前缀。
func TestDispatchModelCatalogs(t *testing.T) {
	codex := parseCodexDispatchModels([]byte(`{"models":[{"slug":"visible","visibility":"list","supported_reasoning_levels":[{"effort":"high"},{"effort":"ultra"},{"effort":"invalid"}]},{"slug":"hidden","visibility":"hide"}]}`))
	if !reflect.DeepEqual(codex, []dispatchModel{{ID: "visible", Efforts: []string{"high", "ultra"}}}) {
		t.Fatalf("wrong Codex model catalog: %+v", codex)
	}
	pi := parsePiDispatchModels([]byte("provider model context max-out thinking images\ncompany model-a 100K 20K yes no\nother model-a 100K 20K no no\n"))
	if !reflect.DeepEqual(pi, []dispatchModel{{ID: "company/model-a"}, {ID: "other/model-a"}}) {
		t.Fatalf("wrong Pi model catalog: %+v", pi)
	}
	omp := parseOMPDispatchModels([]byte(`{"models":[{"selector":"provider/model"},{"provider":"other","id":"model"}]}`))
	if !reflect.DeepEqual(omp, []dispatchModel{{ID: "provider/model"}, {ID: "other/model"}}) {
		t.Fatalf("wrong Oh My Pi catalog: %+v", omp)
	}
}

// TestDesktopDispatchProfileBridge 验证私有桥接能读取模型列表、保存独立的工程师配置并全局启停。
func TestDesktopDispatchProfileBridge(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixture is a POSIX shell script")
	}
	bin := t.TempDir()
	const cli = `#!/bin/sh
test "$*" = "--offline --no-extensions --list-models" || exit 2
printf 'provider model context max-out thinking images\ncompany model-a 100K 20K yes no\n'`
	if err := os.WriteFile(filepath.Join(bin, "pi"), []byte(cli), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	core, _, board, _ := newDispatchTestBoard(t)
	d := newDesktopDispatch(core, t.TempDir(), nil)
	t.Cleanup(d.close)
	const origin = "http://localhost:7070"
	handler := d.wrap(origin, http.NotFoundHandler())
	request := func(method, query, body string, output any) {
		t.Helper()
		req := httptest.NewRequest(method, d.path+query, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("X-Slate-Desktop", "dispatch")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("bridge %s status=%d body=%s", method, res.Code, res.Body.String())
		}
		if err := json.Unmarshal(res.Body.Bytes(), output); err != nil {
			t.Fatal(err)
		}
	}
	var models []dispatchModel
	request(http.MethodGet, "?host=pi", "", &models)
	if !reflect.DeepEqual(models, []dispatchModel{{ID: "company/model-a"}}) {
		t.Fatalf("unexpected model choices: %+v", models)
	}
	var state dispatchState
	id, other := board.Engineers[0].ID, board.Engineers[1].ID
	request(http.MethodPatch, fmt.Sprintf("?engineer_id=%d", id), `{"host":"pi","model":"company/model-a","effort":"high"}`, &state)
	if !state.Status[id].Available || state.Status[other].Available || state.Config.Enabled {
		t.Fatalf("unexpected initial availability: %+v", state.Status)
	}
	request(http.MethodPatch, fmt.Sprintf("?engineer_id=%d", other), `{"host":"pi","model":"","effort":""}`, &state)
	if state.Config.Profiles[id].Model != "company/model-a" || state.Config.Profiles[other].Model != "" {
		t.Fatalf("saving another engineer replaced the first: %+v", state.Config)
	}
	request(http.MethodPut, "", `{"enabled":true}`, &state)
	if !state.Config.Enabled || !state.Status[id].Available || state.Status[other].Available {
		t.Fatalf("unexpected enabled state: %+v", state)
	}
	request(http.MethodPut, "", `{"enabled":false}`, &state)
	if state.Config.Enabled || state.Config.Profiles[id].Effort != "high" {
		t.Fatalf("stopping discarded engineer configuration: %+v", state.Config)
	}
}

func TestDispatchAutomaticEffort(t *testing.T) {
	resetDispatchCatalogCache()
	t.Cleanup(resetDispatchCatalogCache)
	installFakeCodexCatalog(t, bundledLunaNoNone)
	t.Setenv("CODEX_HOME", t.TempDir())
	auto := dispatchProfile{Host: "codex", Model: "fixture-model"}
	for phase, want := range map[string]string{"prepare": "low", "development": "medium", "review": "high", "keywords": "", "context": ""} {
		if got := auto.forPhase(t.Context(), phase); got.Effort != want {
			t.Errorf("%s got %q, want %q", phase, got.Effort, want)
		}
		fixed := testDispatchProfile("codex")
		if fixed.forPhase(t.Context(), phase) != fixed {
			t.Errorf("%s changed explicit effort", phase)
		}
	}
}

func TestTesterAutomaticEffort(t *testing.T) {
	for _, host := range []string{"claude", "codex", "pi", "on-my-pi"} {
		job := dispatchJob{profile: dispatchProfile{Host: host, Model: "fixture-model"}}
		job.engineer.Kind = "review"
		if got := job.formalProfile(t.Context(), "development"); got.Effort != "high" {
			t.Error(got)
		}
		job.profile.Effort = "low"
		if got := job.formalProfile(t.Context(), "review"); got.Effort != "low" {
			t.Error(got)
		}
	}
}
