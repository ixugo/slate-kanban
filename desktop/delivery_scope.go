package desktop

import (
	"errors"

	"slate-kanban/internal/core/kanban"
)

// checkHostScope 在正式宿主返回时拒绝缺报，避免提交或更新任务后才发现范围无效。
func checkHostScope(reply dispatchReply, required bool) error {
	if !required || (reply.Outcome != outcomeReady && reply.Outcome != outcomeReported) {
		return nil
	}
	_, scope, err := kanban.SplitDeliveryScope(reply.Summary)
	if err != nil {
		return errors.Join(errUnconfirmedRun, err)
	}
	if scope == nil {
		return errors.Join(errUnconfirmedRun, errors.New("研发交接缺少 Slate scope 末行"))
	}
	return nil
}

// 范围仅针对本次研发交接，审核结论继续独立记录。
const scopeInstructions = `
Required for ready and reported. End the development summary with one standalone line Slate scope: {"kind":"full"} using prototype, full, limited or integration. For deferred checks include "unverified":[{"item":"check","owner":"responsible person or task"}]. Full permits none; limited and integration require one or more. Optional follow_up_of, regression_of and verifies are arrays of existing same-board numeric task IDs. For development-only missing UI runtime evidence follow the runtime screenshot instructions: limited, item starting with 运行截图：, owner 独立审查. Never defer required safety or correctness checks.`
