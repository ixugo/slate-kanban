package desktop

import (
	"regexp"
	"slices"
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

// valid 允许保存未完成配置，但有值的字段必须符合所选工具的参数格式。
func (p dispatchProfile) valid() bool {
	if p.Host == "" {
		return p.Model == "" && p.Effort == ""
	}
	host := dispatchHostSpec(p.Host)
	return host != nil && (p.Model == "" || validDispatchModel(p.Model)) &&
		(p.Effort == "" || slices.Contains(host.efforts, p.Effort))
}

// available 只在模型明确、配置合法且本机能找到工具时返回可用。
func (p dispatchProfile) available(installed map[string]bool) bool {
	return p.Model != "" && p.valid() && installed[p.Host]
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
