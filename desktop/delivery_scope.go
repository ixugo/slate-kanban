package desktop

// 范围独立于审核结果，旧宿主不提交时继续保留原有流程。
const scopeInstructions = `
End the development summary with one standalone line Slate scope: {"kind":"full"} using prototype, full, limited or integration. For deferred checks include "unverified":[{"item":"check","owner":"responsible person or task"}]. Full permits none; limited and integration require one or more. Optional follow_up_of, regression_of and verifies are arrays of existing same-board numeric task IDs. Never defer required safety or correctness checks.`
