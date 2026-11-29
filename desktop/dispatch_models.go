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
	models []dispatchModel
	at     time.Time
}

// cachedDispatchModels 带短时内存缓存地读取模型目录，避免调度循环频繁拉起 CLI。
func cachedDispatchModels(ctx context.Context, host string) []dispatchModel {
	now := time.Now()
	dispatchCatalogMu.RLock()
	if entry, ok := dispatchCatalogCache[host]; ok && now.Sub(entry.at) < dispatchCatalogTTL {
		models := entry.models
		dispatchCatalogMu.RUnlock()
		return models
	}
	dispatchCatalogMu.RUnlock()
	models := listDispatchModels(ctx, host)
	dispatchCatalogMu.Lock()
	dispatchCatalogCache[host] = dispatchCatalogEntry{models: models, at: now}
	dispatchCatalogMu.Unlock()
	return models
}

type dispatchModel struct {
	ID      string   `json:"id"`
	Efforts []string `json:"efforts,omitempty"`
}

// listDispatchModels 读取工具提供的模型建议。目录不可用时仍允许用户填写明确的模型 ID。
func listDispatchModels(ctx context.Context, host string) []dispatchModel {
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

// codexDispatchModelsFromDisk 只读 Codex 本地 models_cache.json，不拉起 CLI。
func codexDispatchModelsFromDisk() []dispatchModel {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".codex")
		}
	}
	if dir == "" {
		return nil
	}
	file, err := os.Open(filepath.Join(dir, "models_cache.json"))
	if err != nil {
		return nil
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, dispatchCatalogMax+1))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || len(raw) > dispatchCatalogMax {
		return nil
	}
	return parseCodexDispatchModels(raw)
}

// dispatchModelsFromDisk 供调度热路径查模型档位，避免频繁拉起 CLI。
func dispatchModelsFromDisk(host string) []dispatchModel {
	switch host {
	case "codex":
		return codexDispatchModelsFromDisk()
	default:
		return nil
	}
}

// codexDispatchModels 优先使用 Codex 已有的本地模型缓存，缺失时读 CLI 内置目录，不请求远程刷新。
func codexDispatchModels(ctx context.Context) []dispatchModel {
	if models := codexDispatchModelsFromDisk(); len(models) > 0 {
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
