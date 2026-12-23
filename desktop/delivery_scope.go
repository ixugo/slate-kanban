package desktop

import (
	"errors"

	"slate-kanban/internal/core/kanban"
)

// Resolve the new typed object directly. Only legacy replies use the old
// trailing Markdown JSON marker; reject ambiguous dual inputs.
func resolveHostScope(reply dispatchReply) (string, *kanban.DeliveryScope, error) {
	if reply.structured != nil {
		if reply.DeliveryScope != nil {
			if err := kanban.ValidateDeliveryScopeCoverage(reply.DeliveryScope); err != nil {
				return "", nil, err
			}
		}
		return reply.Summary, reply.DeliveryScope, nil
	}
	summary, legacy, err := kanban.SplitDeliveryScope(reply.Summary)
	if err != nil {
		return "", nil, err
	}
	if reply.DeliveryScope != nil {
		if legacy != nil {
			return "", nil, kanban.ErrInvalidInput.WithMsg("请勿同时提供 delivery_scope 和 summary 中的 Slate scope")
		}
		if err := kanban.ValidateDeliveryScopeCoverage(reply.DeliveryScope); err != nil {
			return "", nil, err
		}
		return summary, reply.DeliveryScope, nil
	}
	return summary, legacy, nil
}

func checkHostScope(reply dispatchReply, required bool) error {
	if !required || (reply.Outcome != outcomeReady && reply.Outcome != outcomeReported) {
		return nil
	}
	_, scope, err := resolveHostScope(reply)
	if err != nil {
		return errors.Join(errUnconfirmedRun, errReceiptScope, err)
	}
	if scope == nil {
		return errors.Join(errUnconfirmedRun, errReceiptScope, errors.New("研发交接缺少 delivery_scope 对象"))
	}
	return nil
}

const scopeInstructions = `
For ready and reported, provide the top-level JSON field "delivery_scope", an object with kind (prototype, full, limited or integration). Example: {"kind":"full","unverified":[],"follow_up_of":null,"regression_of":null,"verifies":null}. For deferred checks include "unverified":[{"item":"check","owner":"responsible person or task"}]. Full permits none; limited and integration require one or more. Optional follow_up_of, regression_of and verifies are arrays of existing same-board numeric task IDs (null preserves prior links). For development-only missing UI runtime evidence use limited, an item starting with 运行截图：, and owner 独立审查. Do not embed Slate scope JSON in summary when using the top-level object. Older receipts with a standalone Slate scope: {"kind":"full"} line are compatible; do not combine both. Never defer required safety or correctness checks. For blocked or continue, delivery_scope is null.`
