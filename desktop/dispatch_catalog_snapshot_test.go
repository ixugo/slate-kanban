package desktop

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// resetDispatchCatalogCache 清空统一目录快照，避免测试之间互相污染。
func resetDispatchCatalogCache() {
	dispatchCatalogMu.Lock()
	clear(dispatchCatalogCache)
	dispatchCatalogMu.Unlock()
}

// installFakeCodexCatalog 安装假的 codex，可按需响应内置目录子命令并把调用记到 log。
func installFakeCodexCatalog(t *testing.T, bundled []byte) (log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	bin := t.TempDir()
	log = filepath.Join(bin, "codex-calls.log")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
case "$*" in
  "debug models --bundled") cat <<'JSON'
%s
JSON
  exit 0 ;;
esac
exit 2
`, log, bundled)
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	return log
}

// codexHomeDir 准备并固定本次测试用的 CODEX_HOME。
func codexHomeDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "codex-home")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", dir)
	return dir
}

// writeCodexModelsCache 把 Codex 磁盘目录写到当前 CODEX_HOME。
func writeCodexModelsCache(t *testing.T, dir, raw string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}

const lunaSlug = "gpt-5.6-luna"

// bundledLunaNoNone 是内置目录里仅有 low~max、不含 none 的 Luna 条目。
var bundledLunaNoNone = []byte(`{"models":[{"slug":"gpt-5.6-luna","visibility":"list","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"}]}]}`)

// TestDispatchCatalogSnapshotBundledRejectsNone 磁盘目录缺失时，应用 CLI 内置目录判定 none 不可用且不启动 worker。
func TestDispatchCatalogSnapshotBundledRejectsNone(t *testing.T) {
	resetDispatchCatalogCache()
	installFakeCodexCatalog(t, bundledLunaNoNone)
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "missing"))
	ctx := context.Background()
	installed := map[string]bool{"codex": true}
	legacy := dispatchProfile{Host: "codex", Model: lunaSlug, Effort: "none"}
	if legacy.available(ctx, installed) {
		t.Fatal("内置目录不含 none 时，旧配置应显示不可用")
	}
	if legacy.valid(ctx) {
		t.Fatal("保存校验也应拒绝 none")
	}
	installFakeClaude(t)
	core, _, board, _ := newDispatchTestBoard(t)
	d := newDesktopDispatch(core, t.TempDir(), nil)
	t.Cleanup(d.close)
	cfg := dispatchConfig{
		Enabled:  true,
		Profiles: map[int64]dispatchProfile{board.Engineers[0].ID: legacy},
	}
	if err := saveDispatchConfig(d.file, cfg); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.config = cfg
	d.mu.Unlock()
	if d.cancel == nil {
		d.start(cfg)
	}
	t.Cleanup(func() { d.stop() })
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		st := d.status[board.Engineers[0].ID]
		d.mu.Unlock()
		if st.State != "" && st.State != "idle" {
			t.Fatalf("非法档位不应启动领取协程，状态=%q", st.State)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestDispatchCatalogSnapshotRejectsStaleNoneAfterDiskUpdate 磁盘目录去掉 none 后，保存与可用性都立刻拒绝 none。
func TestDispatchCatalogSnapshotRejectsStaleNoneAfterDiskUpdate(t *testing.T) {
	resetDispatchCatalogCache()
	installFakeCodexCatalog(t, bundledLunaNoNone)
	codexHome := codexHomeDir(t)
	withNone := fmt.Sprintf(`{"models":[{"slug":%q,"visibility":"list","supported_reasoning_levels":[{"effort":"none"},{"effort":"low"},{"effort":"high"}]}]}`, lunaSlug)
	writeCodexModelsCache(t, codexHome, withNone)
	ctx := context.Background()
	snapshotDispatchModels(ctx, "codex")
	withoutNone := fmt.Sprintf(`{"models":[{"slug":%q,"visibility":"list","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]}]}`, lunaSlug)
	writeCodexModelsCache(t, codexHome, withoutNone)
	installFakeClaude(t)
	core, _, board, _ := newDispatchTestBoard(t)
	d := newDesktopDispatch(core, t.TempDir(), nil)
	t.Cleanup(d.close)
	bad := dispatchProfile{Host: "codex", Model: lunaSlug, Effort: "none"}
	if err := d.setProfile(ctx, board.Engineers[0].ID, bad); dispatchSettingsCode(err) != "profile" {
		t.Fatalf("目录更新后保存 none 应返回 400: %v", err)
	}
	if d.state(ctx).Status[board.Engineers[0].ID].Available {
		t.Fatal("状态展示也应标记不可用")
	}
	// 展示接口读到的是最新目录。
	const origin = "http://localhost:7070"
	handler := d.wrap(origin, http.NotFoundHandler())
	req := httptest.NewRequest(http.MethodGet, d.path+"?host=codex", nil)
	req.Header.Set("Origin", origin)
	req.Header.Set("X-Slate-Desktop", "dispatch")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("models GET status=%d", res.Code)
	}
	var models []dispatchModel
	if err := json.Unmarshal(res.Body.Bytes(), &models); err != nil {
		t.Fatal(err)
	}
	for _, m := range models {
		if m.ID == lunaSlug {
			for _, e := range m.Efforts {
				if e == "none" {
					t.Fatal("展示目录仍含 none")
				}
			}
		}
	}
}

// TestDispatchCatalogSnapshotRejectsNoneAfterEmptyCatalog 空表恢复为 low/high 后，none 不可用且宿主不带上非法档位。
func TestDispatchCatalogSnapshotRejectsNoneAfterEmptyCatalog(t *testing.T) {
	resetDispatchCatalogCache()
	log := installFakeCodexCatalog(t, bundledLunaNoNone)
	codexHome := codexHomeDir(t)
	writeCodexModelsCache(t, codexHome, `{"models":[]}`)
	ctx := context.Background()
	snapshotDispatchModels(ctx, "codex")
	installed := map[string]bool{"codex": true}
	profile := dispatchProfile{Host: "codex", Model: lunaSlug, Effort: "none"}
	if !profile.available(ctx, installed) {
		t.Fatal("空表阶段应按工具档位回退，none 暂时可用")
	}
	restored := fmt.Sprintf(`{"models":[{"slug":%q,"visibility":"list","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]}]}`, lunaSlug)
	writeCodexModelsCache(t, codexHome, restored)
	if profile.available(ctx, installed) {
		t.Fatal("目录恢复后 none 应不可用")
	}
	installFakeClaude(t)
	core, _, board, _ := newDispatchTestBoard(t)
	d := newDesktopDispatch(core, t.TempDir(), nil)
	t.Cleanup(d.close)
	if err := d.setProfile(ctx, board.Engineers[0].ID, profile); dispatchSettingsCode(err) != "profile" {
		t.Fatalf("恢复目录后保存 none 应被拒: %v", err)
	}
	work := t.TempDir()
	argvLog := filepath.Join(work, "argv.log")
	codexReply := `#!/bin/sh
printf '%s\n' "$*" >> ` + argvLog + `
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--output-last-message" ]; then
    printf '{"outcome":"plan","summary":"ok","items":""}' > "$2"
    exit 0
  fi
  shift
done
exit 1
`
	bin := filepath.Dir(log)
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(codexReply), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := localDispatchHost(ctx, profile, work, "prompt", true, dispatchSession{}); err == nil {
		t.Fatal("宿主启动应因非法档位失败")
	}
	raw, err := os.ReadFile(argvLog)
	if err == nil && strings.Contains(string(raw), `model_reasoning_effort="none"`) {
		t.Fatalf("宿主参数不应包含非法档位: %s", raw)
	}
	_ = board
}

// TestDispatchCatalogSnapshotCustomModelUnchanged 目录外的自定义模型仍按工具档位，不受模型目录收紧影响。
func TestDispatchCatalogSnapshotCustomModelUnchanged(t *testing.T) {
	resetDispatchCatalogCache()
	writeCodexModelsCache(t, codexHomeDir(t), string(bundledLunaNoNone))
	ctx := context.Background()
	custom := dispatchProfile{Host: "codex", Model: "vendor/custom-model", Effort: "none"}
	if !custom.valid(ctx) || !custom.available(ctx, map[string]bool{"codex": true}) {
		t.Fatal("自定义模型仍应接受 none")
	}
}

// TestDispatchCatalogSnapshotPiEmptyCatalogFallsBack  Pi 只有 thinking 标记或空目录时，按工具档位回退。
func TestDispatchCatalogSnapshotPiEmptyCatalogFallsBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	resetDispatchCatalogCache()
	bin := t.TempDir()
	const piCLI = `#!/bin/sh
test "$*" = "--offline --no-extensions --list-models" || exit 2
printf 'provider model context max-out thinking images\n'
`
	if err := os.WriteFile(filepath.Join(bin, "pi"), []byte(piCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	ctx := context.Background()
	models := listDispatchModels(ctx, "pi")
	if len(models) != 0 {
		t.Fatalf("空 Pi 目录应返回空表: %+v", models)
	}
	profile := dispatchProfile{Host: "pi", Model: "company/model-a", Effort: "high"}
	if !profile.valid(ctx) || !profile.available(ctx, map[string]bool{"pi": true}) {
		t.Fatal("无模型级档位时应回退到工具 thinking 档位")
	}
}

// TestDispatchCatalogSnapshotWorkerSkipsIllegalProfile  refreshWorkers 不把非法档位放进 desired。
func TestDispatchCatalogSnapshotWorkerSkipsIllegalProfile(t *testing.T) {
	resetDispatchCatalogCache()
	installFakeCodexCatalog(t, bundledLunaNoNone)
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "missing"))
	ctx := context.Background()
	core, _, board, _ := newDispatchTestBoard(t)
	run := dispatchRun{
		core: core,
		host: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
			return dispatchReply{}, nil
		},
		installed: func() map[string]bool { return map[string]bool{"codex": true} },
		config:    dispatchConfig{Profiles: map[int64]dispatchProfile{board.Engineers[0].ID: {Host: "codex", Model: lunaSlug, Effort: "none"}}},
	}
	schedule := &dispatchSchedule{workers: map[int64]dispatchWorker{}, active: map[int64]int64{}}
	var workers sync.WaitGroup
	boards, err := core.ListBoards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	run.refreshWorkers(ctx, schedule, &workers, boards)
	if len(schedule.workers) != 0 {
		t.Fatal("非法 profile 不应启动 worker")
	}
}
