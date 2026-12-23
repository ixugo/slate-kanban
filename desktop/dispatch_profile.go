package desktop

import (
	"context"
	"regexp"
	"slices"

	"slate-kanban/internal/core/kanban"
)

// dispatchProfile 是一位工程师在本机执行任务时使用的工具、模型和推理档位。
// 空模型表示还未选定，即使工具已经安装，也不能参与派发。
type dispatchProfile struct {
	Host   string `json:"host"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// 模型标识的最大字节数，同时限制桥接请求中的模型参数长度。
const dispatchModelMax = 256

// 模型允许完整的供应商/模型 ID，禁止空白、通配符和以连字符开头的选项。
var dispatchModelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/+@-]*$`)

// validDispatchModel 检查模型选择能否作为独立的命令行参数传递。
func validDispatchModel(model string) bool {
	return len(model) <= dispatchModelMax && dispatchModelPattern.MatchString(model)
}

// dispatchHostSpec 按持久化的工具标识找到该宿主支持的参数。
func dispatchHostSpec(id string) *hostSpec {
	for i := range desktopHosts {
		if desktopHosts[i].id == id {
			return &desktopHosts[i]
		}
	}
	return nil
}

// allowedEfforts 返回当前配置允许的 effort 档位；展示、保存、可用性和宿主启动共用同一份目录快照。
func (p dispatchProfile) allowedEfforts(ctx context.Context) []string {
	host := dispatchHostSpec(p.Host)
	if host == nil || p.Model == "" {
		return nil
	}
	for _, model := range snapshotDispatchModels(ctx, p.Host) {
		if model.ID == p.Model && len(model.Efforts) > 0 {
			return model.Efforts
		}
	}
	return host.efforts
}

// valid 允许保存未完成配置；目录已知模型档位时 effort 必须在模型列表里，否则仍按工具档位校验。
func (p dispatchProfile) valid(ctx context.Context) bool {
	if p.Host == "" {
		return p.Model == "" && p.Effort == ""
	}
	host := dispatchHostSpec(p.Host)
	if host == nil {
		return false
	}
	if p.Model != "" && !validDispatchModel(p.Model) {
		return false
	}
	if p.Effort == "" {
		return true
	}
	return slices.Contains(p.allowedEfforts(ctx), p.Effort)
}

// available 只在模型明确、配置合法且本机能找到工具时返回可用；档位判断与保存和调度共用快照。
func (p dispatchProfile) available(ctx context.Context, installed map[string]bool) bool {
	if p.Model == "" || !installed[p.Host] {
		return false
	}
	host := dispatchHostSpec(p.Host)
	if host == nil {
		return false
	}
	if !validDispatchModel(p.Model) {
		return false
	}
	if p.Effort == "" {
		return true
	}
	return slices.Contains(p.allowedEfforts(ctx), p.Effort)
}

// modelArgs 将选定的推理档位映射到四种 CLI 的会话级参数，空档位沿用工具默认值。
// 所有参数都随每次调用传递（包括续接），不修改工具的全局设置。
func (p dispatchProfile) modelArgs() []string {
	var args []string
	if p.Model != "" {
		args = append(args, "--model", p.Model)
	}
	if p.Effort == "" {
		return args
	}
	switch p.Host {
	case "codex":
		return append(args, "-c", `model_reasoning_effort="`+p.Effort+`"`)
	case "claude":
		return append(args, "--effort", p.Effort)
	case "pi", "on-my-pi":
		return append(args, "--thinking", p.Effort)
	default:
		return args
	}
}

// Resolve automatic effort per invocation without changing the saved engineer profile.
func (p dispatchProfile) forPhase(ctx context.Context, phase string) dispatchProfile {
	if p.Effort != "" {
		return p
	}
	var effort string
	switch phase {
	case "prepare":
		effort = "low"
	case "review":
		effort = "high"
	case "development":
		effort = "medium"
	default:
		return p
	}
	if slices.Contains(p.allowedEfforts(ctx), effort) {
		p.Effort = effort
	}
	return p
}

func (job dispatchJob) formalProfile(ctx context.Context, phase string) dispatchProfile {
	if job.engineer.Kind == kanban.EngineerReview && phase == "development" {
		phase = "review"
	}
	return job.profile.forPhase(ctx, phase)
}
