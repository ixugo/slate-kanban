package mcpapi

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"slate-kanban/internal/core/kanban"
)

type acceptanceCriterionIn struct {
	CardID    int64                      `json:"card_id"`
	Criterion kanban.AcceptanceCriterion `json:"criterion"`
}

type acceptanceEvidenceBatchIn struct {
	SourceBody string                           `json:"source_body,omitempty" jsonschema:"本批真实证据简述，最多1000字；与各项已有 source_comment_id 二选一"`
	CardID     int64                            `json:"card_id"`
	Evidence   []kanban.AcceptanceEvidenceInput `json:"evidence"`
}

type acceptanceMatrixIn struct {
	CardID  int64                    `json:"card_id"`
	Target  *kanban.AcceptanceTarget `json:"target,omitempty"`
	History bool                     `json:"history,omitempty"`
}

func (a API) registerAcceptanceMatrix(s *mcp.Server, v view) {
	register(s, spec{name: "put_acceptance_criterion", kind: kindWrite, desc: "根据任务原始要求登记具体验收断言及稳定编号；重复登记幂等，只有人可以修改已有断言。"}, a.putAcceptanceCriterion)
	if v == viewAgent {
		register(s, spec{name: "classify_baseline_failure", kind: kindWrite, desc: "独立审查分类固定基线已有的完全相同机器诊断。目标和固定基线真实失败、同条件逐条诊断及重数相同，另有实际定向通过证据。原失败保留。"}, a.classifyBaselineFailure)
		register(s, spec{name: "correct_acceptance_evidence", kind: kindWrite, desc: "显式纠正已成功运行中误绑定为 blocked 的验收证据；必须提供本卡同角色当前租约的新正确有效独立运行、原证据 ID、原因。实际失败不可撤销，历史保留。"}, a.correctAcceptanceEvidence)
		register(s, spec{name: "start_acceptance_batch", kind: kindWrite, desc: "实际执行前原子登记缺失验收断言并开始1到32个同时实际启动的测试，返回稳定 run_id；同一真实 suite 通过 additional_acceptance 预绑定多个同条件断言；不同顺序命令逐次开始。同目标真实重试用 retry_of_run_id 引用本卡同角色同轮失败UUID，提供完全相同的实际验收条件及新request_id；夹具修正说明放finish source_body。"}, a.startAcceptanceBatch)
		register(s, spec{name: "finish_acceptance_batch", kind: kindWrite, desc: "实际执行完成后原子提交真实退出结果/中断、验收断言及短证据；同一真实 suite 用 additional_evidence 提交每项实际结论；必须引用已登记的本轮运行ID，不能伪造或跨工程师。"}, a.finishAcceptanceBatch)
		register(s, spec{name: "record_acceptance_evidence", kind: kindWrite, desc: "批量提交并原子校验本卡证据，引用本轮独立运行 start_test_run/finish_test_run（启动时必须传 acceptance）和实际证据评论；通过须有真实退出码 0；禁止复用研发运行冒充审查。"}, a.recordAcceptanceEvidence)
	}
	register(s, spec{name: "get_acceptance_matrix", kind: kindRead, desc: "读取卡片研发和独立审查验收项；必须提供当前完整条件才能复用 valid 证据，其他状态需补验。history=true 查看旧凭证。"}, a.getAcceptanceMatrix)
}

func (a API) putAcceptanceCriterion(ctx context.Context, actor kanban.Actor, in acceptanceCriterionIn) (any, error) {
	if err := a.core.PutAcceptanceCriterion(ctx, actor, in.CardID, in.Criterion); err != nil {
		return nil, err
	}
	return map[string]any{"criterion": in.Criterion}, nil
}

func (a API) recordAcceptanceEvidence(ctx context.Context, actor kanban.Actor, in acceptanceEvidenceBatchIn) (any, error) {
	results, err := a.core.RecordAcceptanceEvidenceWithSource(ctx, actor, in.CardID, in.Evidence, in.SourceBody)
	return map[string]any{"evidence": results}, err
}

func (a API) getAcceptanceMatrix(ctx context.Context, _ kanban.Actor, in acceptanceMatrixIn) (any, error) {
	matrix, err := a.core.GetAcceptanceMatrix(ctx, in.CardID, in.Target)
	if !in.History {
		matrix.History = nil
	}
	return matrix, err
}

func (a API) startAcceptanceBatch(ctx context.Context, actor kanban.Actor, in kanban.StartAcceptanceBatchInput) (any, error) {
	rows, err := a.core.StartAcceptanceBatch(ctx, actor, in)
	return map[string]any{"runs": rows}, err
}
func (a API) finishAcceptanceBatch(ctx context.Context, actor kanban.Actor, in kanban.FinishAcceptanceBatchInput) (any, error) {
	rows, err := a.core.FinishAcceptanceBatch(ctx, actor, in)
	return map[string]any{"runs": rows}, err
}

func (a API) correctAcceptanceEvidence(ctx context.Context, actor kanban.Actor, in kanban.CorrectAcceptanceEvidenceInput) (any, error) {
	return a.core.CorrectAcceptanceEvidence(ctx, actor, in)
}

func (a API) classifyBaselineFailure(ctx context.Context, actor kanban.Actor, in kanban.ClassifyBaselineFailureInput) (any, error) {
	return a.core.ClassifyBaselineFailure(ctx, actor, in)
}
