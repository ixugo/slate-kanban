package desktop

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// 模型目录只在编辑工程师时按需读取，限制等待时间及缓存文件大小。
	dispatchCatalogTimeout = 10 * time.Second
	dispatchCatalogMax     = 4 << 20
	dispatchCatalogTTL     = time.Minute
)

var (
	dispatchCatalogMu    sync.RWMutex
	dispatchCatalogCache = map[string]dispatchCatalogEntry{}
)

type dispatchCatalogEntry struct {
	models    []dispatchModel
	at        time.Time
	diskMtime time.Time
}

// codexModelsCachePath 返回 Codex 本地 models_cache.json 的路径，找不到时返回空串。
func codexModelsCachePath() string {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".codex")
		}
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "models_cache.json")
}

// codexModelsCacheMtime 读取 Codex 磁盘目录的修改时间，文件不存在时返回零值。
func codexModelsCacheMtime() time.Time {
	path := codexModelsCachePath()
	if path == "" {
		return time.Time{}
	}
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// dispatchCatalogDiskMtime 返回会改变模型档位的本地目录标记，供快照失效判断使用。
func dispatchCatalogDiskMtime(host string) time.Time {
	if host == "codex" {
		return codexModelsCacheMtime()
	}
	return time.Time{}
}

// dispatchCatalogStale 判断内存快照是否已落后于磁盘或超过 TTL。
func dispatchCatalogStale(host string, entry dispatchCatalogEntry, now time.Time) bool {
	if now.Sub(entry.at) >= dispatchCatalogTTL {
		return true
	}
	return !dispatchCatalogDiskMtime(host).Equal(entry.diskMtime)
}

// storeDispatchCatalogSnapshot 把最新目录写进统一快照，展示、保存和调度都读这一份。
func storeDispatchCatalogSnapshot(host string, models []dispatchModel) {
	dispatchCatalogMu.Lock()
	dispatchCatalogCache[host] = dispatchCatalogEntry{
		models:    models,
		at:        time.Now(),
		diskMtime: dispatchCatalogDiskMtime(host),
	}
	dispatchCatalogMu.Unlock()
}

// loadDispatchModels 从工具、磁盘和 CLI 拉取最新模型目录，不读写内存快照。
func loadDispatchModels(ctx context.Context, host string) []dispatchModel {
	models := []dispatchModel{}
	if _, err := lookupDesktopHost(host); err != nil {
		return models
	}
	switch host {
	case "claude":
		models = []dispatchModel{{ID: "sonnet"}, {ID: "opus"}, {ID: "haiku"}, {ID: "fable"}}
	case "codex":
		models = codexDispatchModels(ctx)
	case "pi":
		models = parsePiDispatchModels(runDispatchCatalog(ctx, host, "--offline", "--no-extensions", "--list-models"))
	case "on-my-pi":
		models = parseOMPDispatchModels(runDispatchCatalog(ctx, host, "models", "--json", "--no-extensions"))
	}
	// 模型数与宿主的目录规模一致，按模型 ID 排序去重（O(n log n)）。
	models = slices.DeleteFunc(models, func(model dispatchModel) bool { return !validDispatchModel(model.ID) })
	slices.SortFunc(models, func(a, b dispatchModel) int { return cmp.Compare(a.ID, b.ID) })
	return slices.CompactFunc(models, func(a, b dispatchModel) bool { return a.ID == b.ID })
}

// refreshDispatchCatalog 强制刷新目录并更新快照，模型选择器每次展示都走这里。
func refreshDispatchCatalog(ctx context.Context, host string) []dispatchModel {
	models := loadDispatchModels(ctx, host)
	storeDispatchCatalogSnapshot(host, models)
	return models
}

// snapshotDispatchModels 返回统一目录快照；过期或磁盘变更时自动刷新，调度热路径共用。
func snapshotDispatchModels(ctx context.Context, host string) []dispatchModel {
	now := time.Now()
	dispatchCatalogMu.RLock()
	entry, ok := dispatchCatalogCache[host]
	if ok && !dispatchCatalogStale(host, entry, now) {
		models := entry.models
		dispatchCatalogMu.RUnlock()
		return models
	}
	dispatchCatalogMu.RUnlock()
	return refreshDispatchCatalog(ctx, host)
}

type dispatchModel struct {
	ID      string   `json:"id"`
	Efforts []string `json:"efforts,omitempty"`
}

// listDispatchModels 读取工具提供的模型建议。目录不可用时仍允许用户填写明确的模型 ID。
func listDispatchModels(ctx context.Context, host string) []dispatchModel {
	return refreshDispatchCatalog(ctx, host)
}

// codexDispatchModelsFromDisk 只读 Codex 本地 models_cache.json；第二个返回值表示文件是否成功读出（含空表）。
func codexDispatchModelsFromDisk() ([]dispatchModel, bool) {
	path := codexModelsCachePath()
	if path == "" {
		return nil, false
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, dispatchCatalogMax+1))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || len(raw) > dispatchCatalogMax {
		return nil, false
	}
	return parseCodexDispatchModels(raw), true
}

// codexDispatchModels 优先使用磁盘目录；只有文件缺失时才读 CLI 内置目录，空表不回落到内置目录。
func codexDispatchModels(ctx context.Context) []dispatchModel {
	if models, ok := codexDispatchModelsFromDisk(); ok {
		return models
	}
	return parseCodexDispatchModels(runDispatchCatalog(ctx, "codex", "debug", "models", "--bundled"))
}

// runDispatchCatalog 只执行模型列表命令，限制输出并在取消或超时时结束整个命令进程组。
func runDispatchCatalog(ctx context.Context, host string, args ...string) []byte {
	executable, err := lookupDesktopHost(host)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, dispatchCatalogTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	configureDispatchProcess(cmd)
	cmd.Env = append(cmd.Environ(), "PATH="+desktopHostPath(executable))
	cmd.WaitDelay = 5 * time.Second
	output := newDispatchOutput()
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil
	}
	return output.Bytes()
}

// parseCodexDispatchModels 只提取可列出的模型标识及其支持的 reasoning effort。
func parseCodexDispatchModels(raw []byte) []dispatchModel {
	var catalog struct {
		Models []struct {
			Slug       string `json:"slug"`
			Visibility string `json:"visibility"`
			Levels     []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
		} `json:"models"`
	}
	models := []dispatchModel{}
	if json.Unmarshal(raw, &catalog) != nil {
		return models
	}
	for _, item := range catalog.Models {
		if item.Visibility != "list" {
			continue
		}
		model := dispatchModel{ID: item.Slug}
		for _, level := range item.Levels {
			if slices.Contains(dispatchHostSpec("codex").efforts, level.Effort) {
				model.Efforts = append(model.Efforts, level.Effort)
			}
		}
		models = append(models, model)
	}
	return models
}

// parsePiDispatchModels 将 Pi 的模型表转成精确的 provider/model 选择，避免同名模型命中其他供应商。
func parsePiDispatchModels(raw []byte) []dispatchModel {
	models := []dispatchModel{}
	listed := false
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == "provider" && fields[1] == "model" {
			listed = true
			continue
		}
		if listed && len(fields) >= 6 && (fields[4] == "yes" || fields[4] == "no") {
			models = append(models, dispatchModel{ID: fields[0] + "/" + fields[1]})
		}
	}
	return models
}

// parseOMPDispatchModels 读取 Oh My Pi 机器可读列表中的完整选择器，兼容旧版直接输出数组的格式。
func parseOMPDispatchModels(raw []byte) []dispatchModel {
	type item struct {
		Selector string `json:"selector"`
		Provider string `json:"provider"`
		ID       string `json:"id"`
	}
	var catalog struct {
		Models []item `json:"models"`
	}
	models := []dispatchModel{}
	if json.Unmarshal(raw, &catalog) != nil && json.Unmarshal(raw, &catalog.Models) != nil {
		return models
	}
	for _, entry := range catalog.Models {
		selector := entry.Selector
		if selector == "" && entry.Provider != "" && entry.ID != "" {
			selector = entry.Provider + "/" + entry.ID
		}
		models = append(models, dispatchModel{ID: selector})
	}
	return models
}
