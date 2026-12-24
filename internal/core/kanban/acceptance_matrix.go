package kanban

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"fmt"
	"slices"
	"strings"
)

const maxAcceptanceCriteria = 32

// AcceptanceTarget identifies the tested artifact and conditions. Unknown or
// omitted conditions never match a previous proof. Use a real artifact digest
// (or explicitly "not-applicable" for source-only work).
type AcceptanceTarget struct {
	Revision      string `json:"revision,omitempty"`
	Environment   string `json:"environment,omitempty"`
	WorktreeDirty bool   `json:"worktree_dirty,omitempty,omitzero" jsonschema:"Slate host detected uncommitted work; this proof is not reusable as committed-revision evidence"`
	Binary        string `json:"binary"`
	Parameters    string `json:"parameters" jsonschema:"稳定的实际业务/测试条件标识，不含运行结果、修正过程或临时夹具备注；同目标重试原值不变"`
}

// AcceptanceCriterion is one explicit assertion from the task's acceptance
// requirements. IDs are stable; changing an assertion requires a human.
type AcceptanceCriterion struct {
	ID        string `json:"id"`
	Assertion string `json:"assertion"`
}

// AcceptanceRunScope binds the acceptance assertion and conditions before the
// test starts. The recorded run must match this scope, not merely exit zero.
type AcceptanceRunScope struct {
	CriterionID string           `json:"criterion_id"`
	Assertion   string           `json:"assertion"`
	Target      AcceptanceTarget `json:"target"`
}

func (s AcceptanceRunScope) fingerprint() (string, error) {
	if !testToken.MatchString(s.CriterionID) {
		return "", invalidf("验收项需使用有效的短标识")
	}
	if err := checkText("验收断言", s.Assertion, 1, 240); err != nil || strings.TrimSpace(s.Assertion) != s.Assertion {
		return "", invalidf("验收断言必须为 1 到 240 个字符，且不含首尾空白")
	}
	if err := s.Target.validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:]), nil
}

func (t AcceptanceTarget) validate() error {
	if !fullCommit.MatchString(t.Revision) || !testToken.MatchString(t.Environment) {
		return invalidf("验收条件必须提供完整提交及脱敏环境标识")
	}
	for _, v := range []string{t.Binary, t.Parameters} {
		if err := checkText("制品和参数标识", v, 1, 120); err != nil || strings.TrimSpace(v) != v || strings.EqualFold(v, "unknown") {
			return invalidf("验收条件必须提供明确制品和参数标识；不适用时写 not-applicable")
		}
	}
	return nil
}

// AcceptanceEvidenceInput references an actual recorded test and an existing
// source comment (assertion-specific observation, log excerpt or attachment).
// A blocked observation may omit a test; a pass cannot.
type AcceptanceEvidenceInput struct {
	CardID          int64              `json:"card_id,omitempty"`
	Scope           AcceptanceRunScope `json:"scope"`
	Outcome         string             `json:"outcome" jsonschema:"passed、failed 或 blocked"`
	RunID           string             `json:"run_id,omitempty"`
	SourceCommentID int64              `json:"source_comment_id,omitempty"`
}

type AcceptanceEvidence struct {
	ClaimVersion int64 `json:"claim_version,omitempty"`
	AcceptanceEvidenceInput
	Role                   string                         `json:"role"`
	EngineerID             int64                          `json:"engineer_id"`
	Iteration              int                            `json:"iteration"`
	Actor                  string                         `json:"actor"`
	CommentID              int64                          `json:"comment_id"`
	SourceHash             string                         `json:"source_hash"`
	Correction             *AcceptanceEvidenceCorrection  `json:"correction,omitempty"`
	BaselineClassification *BaselineFailureClassification `json:"baseline_classification,omitempty"`
	ComparisonCommand      string                         `json:"comparison_command,omitempty"` // Read-side labels from the failed actual run.
	ComparisonScope        string                         `json:"comparison_scope,omitempty"`
}

type AcceptanceStatus struct {
	State    string              `json:"state"`
	Evidence *AcceptanceEvidence `json:"evidence,omitempty"`
	Reason   string              `json:"reason,omitempty"`
}

type AcceptanceMatrixItem struct {
	AcceptanceCriterion
	Development AcceptanceStatus `json:"development"`
	Review      AcceptanceStatus `json:"review"`
}

type AcceptanceMatrix struct {
	Items                      []AcceptanceMatrixItem `json:"items"`
	History                    []AcceptanceEvidence   `json:"history,omitempty"`
	UnpreparedDescriptionItems int                    `json:"unprepared_description_items,omitempty"`
}

type acceptanceEvent struct {
	BaselineClassification      *BaselineFailureClassification `json:"baseline_classification,omitempty"`
	Criterion                   *AcceptanceCriterion           `json:"criterion,omitempty"`
	Evidence                    *AcceptanceEvidence            `json:"evidence,omitempty"`
	DescriptionCriterion        *AcceptanceCriterion           `json:"description_criterion,omitempty"`
	RetiredDescriptionCriterion string                         `json:"retired_description_criterion,omitempty"`
	Correction                  *AcceptanceEvidenceCorrection  `json:"correction,omitempty"`
}

type acceptanceExt struct {
	Acceptance *acceptanceEvent `json:"acceptance,omitempty"`
}

type acceptanceState struct {
	manual   []AcceptanceCriterion
	derived  []AcceptanceCriterion
	evidence []AcceptanceEvidence
}

func upsertAcceptanceCriterion(items []AcceptanceCriterion, criterion AcceptanceCriterion) []AcceptanceCriterion {
	for i, old := range items {
		if old.ID == criterion.ID {
			items[i] = criterion
			return items
		}
	}
	return append(items, criterion)
}

func readAcceptanceState(comments []*Comment) (acceptanceState, error) {
	var state acceptanceState
	for _, comment := range comments {
		if !strings.Contains(comment.Ext, `"acceptance"`) {
			continue
		}
		var ext acceptanceExt
		if err := json.Unmarshal([]byte(comment.Ext), &ext); err != nil {
			return acceptanceState{}, err
		}
		if ext.Acceptance == nil {
			continue
		}
		event := ext.Acceptance
		if event.Criterion != nil {
			state.manual = upsertAcceptanceCriterion(state.manual, *event.Criterion)
		}
		if event.DescriptionCriterion != nil {
			state.derived = upsertAcceptanceCriterion(state.derived, *event.DescriptionCriterion)
		}
		if event.RetiredDescriptionCriterion != "" {
			state.derived = slices.DeleteFunc(state.derived, func(item AcceptanceCriterion) bool { return item.ID == event.RetiredDescriptionCriterion })
		}
		if event.Evidence != nil {
			r := *event.Evidence
			r.CommentID = comment.ID
			state.evidence = append(state.evidence, r)
		}
		if event.BaselineClassification != nil {
			classification := *event.BaselineClassification
			classification.CommentID = comment.ID
			for i := range state.evidence {
				if state.evidence[i].CommentID == classification.FailedEvidenceID {
					state.evidence[i].BaselineClassification = &classification
					break
				}
			}
		}
		if event.Correction != nil {
			correction := *event.Correction
			correction.CommentID = comment.ID
			for i := range state.evidence {
				if state.evidence[i].CommentID == correction.EvidenceID {
					state.evidence[i].Correction = &correction
					break
				}
			}
		}
	}
	return state, nil
}

func (state acceptanceState) criteria() []AcceptanceCriterion {
	items := slices.Clone(state.manual)
	for _, derived := range state.derived {
		if !slices.ContainsFunc(items, func(item AcceptanceCriterion) bool {
			return item.ID == derived.ID || item.Assertion == derived.Assertion
		}) {
			items = append(items, derived)
		}
	}
	return items
}

func recoverAcceptance(comments []*Comment) ([]AcceptanceCriterion, []AcceptanceEvidence, error) {
	state, err := readAcceptanceState(comments)
	if err != nil {
		return nil, nil, err
	}
	return state.criteria(), state.evidence, nil
}

// AcceptanceDefinitionDigest fingerprints the effective active criteria only.
// New pass/fail evidence or corrections are dynamic observations, not a change
// to what must be accepted. The formal role prompt can reuse its stable contract
// only while this definition is unchanged.
func AcceptanceDefinitionDigest(comments []*Comment) (string, error) {
	criteria, _, err := recoverAcceptance(comments)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(criteria)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func (u *unit) appendAcceptance(ctx context.Context, actor Actor, card *Card, event acceptanceEvent) (*Comment, error) {
	raw, err := json.Marshal(acceptanceExt{Acceptance: &event})
	if err != nil {
		return nil, err
	}
	if err := checkCommentExt(string(raw)); err != nil {
		return nil, err
	}
	// Hidden append-only marker, not another large user-visible report.
	comment, _, err := u.addComment(ctx, actor, card, "", string(raw))
	return comment, err
}

// PutAcceptanceCriterion creates a durable criterion or idempotently returns
// the existing one. A human can amend an assertion; old evidence is preserved
// but can no longer establish the amended criterion.
func (c Core) PutAcceptanceCriterion(ctx context.Context, actor Actor, cardID int64, criterion AcceptanceCriterion) error {
	if err := requireWriter(actor); err != nil {
		return err
	}
	if err := validateAcceptanceCriterion(criterion); err != nil {
		return err
	}
	boardID, err := c.boardOfCard(ctx, cardID)
	if err != nil {
		return err
	}
	return c.run(ctx, boardID, func(u *unit) error {
		card, err := u.loadCard(ctx, boardID, cardID)
		if err != nil {
			return err
		}
		if err = u.checkCardWritable(actor, card); err != nil {
			return err
		}
		if err = u.checkAcceptanceFence(ctx, actor, card); err != nil {
			return err
		}
		return u.putAcceptanceCriterion(ctx, actor, card, criterion)
	})
}

func validateAcceptanceCriterion(criterion AcceptanceCriterion) error {
	if !testToken.MatchString(criterion.ID) || strings.TrimSpace(criterion.Assertion) != criterion.Assertion {
		return invalidf("无效验收项")
	}
	if err := checkText("验收断言", criterion.Assertion, 1, 240); err != nil {
		return err
	}
	return nil
}

func (u *unit) putAcceptanceCriterion(ctx context.Context, actor Actor, card *Card, criterion AcceptanceCriterion) error {
	comments, err := u.comment.ListByCard(ctx, card.ID)
	if err != nil {
		return wrapDB("读取验收项", err)
	}
	state, err := readAcceptanceState(comments)
	if err != nil {
		return err
	}
	for _, existing := range state.derived {
		if existing.ID == criterion.ID {
			if existing == criterion {
				return nil
			}
			return invalidf("描述中的验收项请通过修改任务描述进行变更")
		}
		if actor.IsAgent() && existing.Assertion == criterion.Assertion {
			return invalidf("该验收断言已存在，请使用编号 %s", existing.ID)
		}
	}
	if descriptionAcceptanceID.MatchString(criterion.ID) && !slices.ContainsFunc(state.manual, func(existing AcceptanceCriterion) bool { return existing.ID == criterion.ID }) {
		return invalidf("该描述验收编号不存在或已失效，请读取当前验收矩阵")
	}
	criteria := state.criteria()
	found := false
	for _, existing := range criteria {
		if existing.ID != criterion.ID {
			continue
		}
		if existing == criterion {
			return nil
		}
		if !actor.IsHuman() {
			return ErrHumanOnly.WithMsg("只有人可以修改已存在的验收断言")
		}
		found = true
	}
	if !found && len(criteria) >= maxAcceptanceCriteria {
		return invalidf("每张卡最多 %d 个验收项", maxAcceptanceCriteria)
	}
	_, err = u.appendAcceptance(ctx, actor, card, acceptanceEvent{Criterion: &criterion})
	return err
}

func sourceDigest(c *Comment) string {
	hash := sha256.Sum256([]byte(c.Body))
	return hex.EncodeToString(hash[:])
}

func acceptanceRole(ctx context.Context, u *unit, card *Card) (string, error) {
	cols, err := u.column.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return "", wrapDB("读取列", err)
	}
	col := columnByID(cols, card.ColumnID)
	if col == nil || col.IsDone {
		return "", invalidf("仅可在研发或审查过程中记录验收证据")
	}
	review := col.WorkflowStage == "review" || deliveryReviewColumn(col, cols)
	if card.ClaimEngineerID != 0 {
		team, err := u.engineer.ListByBoard(ctx, card.BoardID)
		if err != nil {
			return "", wrapDB("读取工程师", err)
		}
		for _, m := range team {
			if m.ID != card.ClaimEngineerID {
				continue
			}
			role := stageOf(m.Kind)
			if (role == EngineerReview) != review {
				return "", invalidf("当前工程师角色与工作阶段不匹配")
			}
			return role, nil
		}
		return "", invalidf("当前工程师不在项目名册")
	}
	// Without a named review engineer the system cannot assert independence.
	if review {
		return "", invalidf("独立审查证据需要测试工程师名额")
	}
	return EngineerDev, nil
}

// RecordAcceptanceEvidence is the single-item convenience method.
func (c Core) RecordAcceptanceEvidence(ctx context.Context, actor Actor, in AcceptanceEvidenceInput) (AcceptanceEvidence, error) {
	results, err := c.RecordAcceptanceEvidenceBatch(ctx, actor, in.CardID, []AcceptanceEvidenceInput{in})
	if err != nil {
		return AcceptanceEvidence{}, err
	}
	return results[0], nil
}

// RecordAcceptanceEvidenceBatch validates all observations and stores them in
// one board transaction. A rejected item rolls back every item in the call.
func (c Core) RecordAcceptanceEvidenceBatch(ctx context.Context, actor Actor, cardID int64, items []AcceptanceEvidenceInput) ([]AcceptanceEvidence, error) {
	return c.RecordAcceptanceEvidenceWithSource(ctx, actor, cardID, items, "")
}

// RecordAcceptanceEvidenceWithSource additionally accepts one concise source
// comment for the whole batch. It is written under the same active lease and
// transaction as the observations, and an exact retry reuses that comment.
func (c Core) RecordAcceptanceEvidenceWithSource(ctx context.Context, actor Actor, cardID int64, items []AcceptanceEvidenceInput, sourceBody string) ([]AcceptanceEvidence, error) {
	if err := requireAgent(actor); err != nil {
		return nil, err
	}
	sourceBody, err := validateAcceptanceEvidenceBatch(items, sourceBody)
	if err != nil {
		return nil, err
	}
	boardID, err := c.boardOfCard(ctx, cardID)
	if err != nil {
		return nil, err
	}
	var results []AcceptanceEvidence
	err = c.run(ctx, boardID, func(u *unit) error {
		card, err := u.loadCard(ctx, boardID, cardID)
		if err != nil {
			return err
		}
		if err = u.checkCardWritable(actor, card); err != nil {
			return err
		}
		if err = u.checkAcceptanceFence(ctx, actor, card); err != nil {
			return err
		}
		results, err = u.recordAcceptanceBatch(ctx, actor, card, items, sourceBody, "evidence")
		return err
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func validateAcceptanceEvidenceBatch(items []AcceptanceEvidenceInput, sourceBody string) (string, error) {
	if len(items) == 0 || len(items) > maxAcceptanceCriteria {
		return "", invalidf("每批验收证据需包含 1 到 %d 项", maxAcceptanceCriteria)
	}
	sourceBody = strings.TrimSpace(sourceBody)
	if sourceBody != "" {
		if err := checkText("原始证据", sourceBody, 1, 1000); err != nil {
			return "", err
		}
		if strings.Contains(sourceBody, testPrefix) || strings.Contains(sourceBody, decisionLine) || reviewLine.MatchString(reworkText(sourceBody)) {
			return "", invalidf("证据正文只记录实际观测，不接收测试计时、审查或决策回执文本")
		}
		for _, item := range items {
			if item.SourceCommentID != 0 {
				return "", invalidf("新证据正文与已有评论 ID 二选一")
			}
		}
	}
	return sourceBody, nil
}

func (u *unit) recordAcceptanceBatch(ctx context.Context, actor Actor, card *Card, items []AcceptanceEvidenceInput, sourceBody, field string) ([]AcceptanceEvidence, error) {
	var results []AcceptanceEvidence
	role, err := acceptanceRole(ctx, u, card)
	if err != nil {
		return nil, err
	}
	comments, err := u.comment.ListByCard(ctx, card.ID)
	if err != nil {
		return nil, wrapDB("读取验收证据", err)
	}
	criteria, evidence, err := recoverAcceptance(comments)
	if err != nil {
		return nil, err
	}
	var sourceID int64
	if sourceBody != "" {
		sourceID = findAcceptanceSource(actor, card, role, sourceBody, items, comments, evidence)
		if sourceID == 0 {
			source, _, err := u.addComment(ctx, actor, card, sourceBody, "")
			if err != nil {
				return nil, err
			}
			comments = append(comments, source)
			sourceID = source.ID
		}
	}
	for i, in := range items {
		if sourceID != 0 {
			in.SourceCommentID = sourceID
		}
		if in.CardID != 0 && in.CardID != card.ID {
			return nil, invalidf("%s[%d] 必须属于同一张卡", field, i)
		}
		in.CardID = card.ID
		result, err := u.recordAcceptanceEvidence(ctx, actor, card, role, comments, criteria, evidence, in)
		if err != nil {
			return nil, acceptanceItemError(field, i, err)
		}
		results = append(results, result)
		evidence = append(evidence, result)
	}
	return results, nil
}

// A completed exact request can be retried without another visible comment.
// Prior observations must all share this comment and the current claim.
func findAcceptanceSource(actor Actor, card *Card, role, body string, items []AcceptanceEvidenceInput, comments []*Comment, history []AcceptanceEvidence) int64 {
	for i := len(comments) - 1; i >= 0; i-- {
		candidate := comments[i]
		if candidate.Author != actor.Name || candidate.AuthorKind != string(ActorAgent) || candidate.Body != body {
			continue
		}
		all := true
		for _, item := range items {
			item.CardID, item.SourceCommentID = card.ID, candidate.ID
			found := false
			for _, prior := range history {
				if prior.AcceptanceEvidenceInput == item && prior.Actor == actor.Name && prior.Role == role && prior.EngineerID == card.ClaimEngineerID && prior.Iteration == card.Iteration && prior.ClaimVersion == card.Version {
					found = true
					break
				}
			}
			if !found {
				all = false
				break
			}
		}
		if all {
			return candidate.ID
		}
	}
	return 0
}

func (u *unit) recordAcceptanceEvidence(ctx context.Context, actor Actor, card *Card, role string, comments []*Comment, criteria []AcceptanceCriterion, evidence []AcceptanceEvidence, in AcceptanceEvidenceInput) (AcceptanceEvidence, error) {
	fp, err := in.Scope.fingerprint()
	if err != nil {
		return AcceptanceEvidence{}, err
	}
	if in.SourceCommentID <= 0 || (in.Outcome != "passed" && in.Outcome != "failed" && in.Outcome != "blocked") || (in.Outcome != "blocked" && in.RunID == "") {
		return AcceptanceEvidence{}, invalidf("验收证据需引用本卡实际运行及原始评论；阻塞项可无运行")
	}
	found := false
	for _, criterion := range criteria {
		if criterion.ID == in.Scope.CriterionID && criterion.Assertion == in.Scope.Assertion {
			found = true
			break
		}
	}
	if !found {
		return AcceptanceEvidence{}, invalidf("验收项不存在或断言已变更")
	}
	var source *Comment
	for _, comment := range comments {
		if comment.ID == in.SourceCommentID && comment.Author == actor.Name && comment.AuthorKind == string(ActorAgent) && strings.TrimSpace(comment.Body) != "" {
			source = comment
			break
		}
	}
	if source == nil {
		return AcceptanceEvidence{}, invalidf("找不到本卡当前操作者的原始证据评论")
	}
	if in.RunID != "" {
		row, err := u.timedTest.Find(ctx, card.ID, "", in.RunID)
		if err != nil {
			return AcceptanceEvidence{}, wrapDB("读取验收运行", err)
		}
		r := row.Run
		if row.ID == "" || r.Agent != actor.Name || r.EngineerID != card.ClaimEngineerID || r.Iteration != card.Iteration || !r.matchesAcceptanceFingerprint(fp) || r.AcceptanceRole != role || r.AcceptanceClaimVersion != card.Version || r.Revision != in.Scope.Target.Revision || r.Environment != in.Scope.Target.Environment {
			return AcceptanceEvidence{}, invalidf("验收运行必须由本轮当前工程师发起并匹配完整验收条件")
		}
		if (in.Outcome == "passed" && (r.State != "passed" || r.Exit != "0")) || (in.Outcome == "failed" && r.State != "failed") {
			return AcceptanceEvidence{}, invalidf("验收结果与实际运行终态不一致")
		}
		if source.CreatedAt.UnixMilli() < r.StartMS+r.DurationMS {
			return AcceptanceEvidence{}, invalidf("原始证据早于本次运行结束")
		}
	}
	if role == EngineerReview {
		for _, prior := range evidence {
			if prior.Role == EngineerDev && prior.EngineerID == card.ClaimEngineerID {
				return AcceptanceEvidence{}, invalidf("本卡研发工程师不能作为独立审查工程师提交证据")
			}
		}
	}
	result := AcceptanceEvidence{AcceptanceEvidenceInput: in, ClaimVersion: card.Version, Role: role, EngineerID: card.ClaimEngineerID, Iteration: card.Iteration, Actor: actor.Name, SourceHash: sourceDigest(source)}
	for _, prior := range evidence {
		if prior.AcceptanceEvidenceInput == in && prior.Role == role && prior.EngineerID == result.EngineerID && prior.Iteration == result.Iteration && prior.Actor == result.Actor && prior.SourceHash == result.SourceHash && prior.ClaimVersion == result.ClaimVersion {
			return prior, nil
		}
	}
	comment, err := u.appendAcceptance(ctx, actor, card, acceptanceEvent{Evidence: &result})
	if err != nil {
		return AcceptanceEvidence{}, err
	}
	result.CommentID = comment.ID
	return result, nil
}

// GetAcceptanceMatrix returns preserved proofs and current applicability.
// No target means no proof is reusable. Review never inherits a dev pass.
func (c Core) GetAcceptanceMatrix(ctx context.Context, cardID int64, target *AcceptanceTarget) (AcceptanceMatrix, error) {
	if target != nil {
		if err := target.validate(); err != nil {
			return AcceptanceMatrix{}, err
		}
	}
	card, err := c.GetCard(ctx, cardID)
	if err != nil {
		return AcceptanceMatrix{}, err
	}
	comments, err := c.store.Comment().ListByCard(ctx, cardID)
	if err != nil {
		return AcceptanceMatrix{}, wrapDB("读取验收证据", err)
	}
	criteria, evidence, err := recoverAcceptance(comments)
	if err != nil {
		return AcceptanceMatrix{}, err
	}
	rows, err := c.store.TimedTest().ListByCard(ctx, cardID)
	if err != nil {
		return AcceptanceMatrix{}, wrapDB("读取验收运行", err)
	}
	runs := map[string]TestRun{}
	for _, row := range rows {
		runs[row.ID] = row.Run
	}
	// A resumed independent reviewer can copy the actual opaque labels of
	// a failed run rather than guess them or load another long history.
	for i := range evidence {
		ev := &evidence[i]
		if ev.Role == EngineerReview && ev.Outcome == "failed" && ev.BaselineClassification == nil {
			if r, ok := runs[ev.RunID]; ok && r.State == "failed" {
				ev.ComparisonCommand, ev.ComparisonScope = r.Command, r.Scope
			}
		}
	}
	sources := map[int64]*Comment{}
	for _, comment := range comments {
		sources[comment.ID] = comment
	}
	desired, omitted := descriptionAcceptance(card.Description)
	for _, item := range desired {
		if !slices.ContainsFunc(criteria, func(existing AcceptanceCriterion) bool {
			return existing.ID == item.ID || existing.Assertion == item.Assertion
		}) {
			omitted++
		}
	}
	out := AcceptanceMatrix{Items: make([]AcceptanceMatrixItem, 0, len(criteria)), History: evidence, UnpreparedDescriptionItems: omitted}
	for _, criterion := range criteria {
		out.Items = append(out.Items, AcceptanceMatrixItem{AcceptanceCriterion: criterion,
			Development: acceptanceStatus(criterion, target, evidence, runs, sources, EngineerDev),
			Review:      acceptanceStatus(criterion, target, evidence, runs, sources, EngineerReview)})
	}
	return out, nil
}

func acceptanceStatus(criterion AcceptanceCriterion, target *AcceptanceTarget, history []AcceptanceEvidence, runs map[string]TestRun, sources map[int64]*Comment, role string) AcceptanceStatus {
	if target == nil || target.WorktreeDirty {
		reason := "未指定当前完整验收条件；历史凭证仅供核对"
		if target != nil && target.WorktreeDirty {
			reason = "工作区有未提交变更；测试结果仅供本轮核对，不代表基线提交通过"
		}
		out := AcceptanceStatus{State: "unknown", Reason: reason}
		for i := len(history) - 1; i >= 0; i-- {
			if ev := history[i]; ev.Correction == nil && ev.Scope.CriterionID == criterion.ID && ev.Role == role {
				out.Evidence = &ev
				break
			}
		}
		return out
	}
	for i := len(history) - 1; i >= 0; i-- {
		ev := history[i]
		if ev.Correction != nil || ev.Scope.CriterionID != criterion.ID || ev.Role != role {
			continue
		}
		// The newest recorded result for these exact conditions decides the
		// status; different conditions remain accessible but not reusable.
		if ev.Scope.Assertion != criterion.Assertion || ev.Scope.Target != *target {
			continue
		}
		out := AcceptanceStatus{State: "unknown", Evidence: &ev}
		source := sources[ev.SourceCommentID]
		if source == nil || sourceDigest(source) != ev.SourceHash {
			out.Reason = "原始证据缺失或已变化"
			return out
		}
		if ev.Outcome == "blocked" {
			out.State = "blocked"
			return out
		}
		r, ok := runs[ev.RunID]
		fp, _ := ev.Scope.fingerprint()
		if !ok || !r.matchesAcceptanceFingerprint(fp) || r.AcceptanceRole != role || r.Agent != ev.Actor || r.EngineerID != ev.EngineerID || r.Iteration != ev.Iteration || (ev.ClaimVersion != 0 && r.AcceptanceClaimVersion != ev.ClaimVersion) {
			out.Reason = "原始运行缺失或不匹配"
			return out
		}
		switch {
		case ev.Outcome == "passed" && r.State == "passed" && r.Exit == "0":
			out.State = "valid"
		case ev.Outcome == "failed" && r.State == "failed":
			out.State = "invalid"
			out.Reason = "验收未通过"
			if ev.BaselineClassification != nil && ev.BaselineClassification.FailedEvidenceID == ev.CommentID {
				out.State = "known_baseline"
				out.Reason = "独审记录历史基线相同诊断；原运行仍失败，不等于通过"
			}
		default:
			out.Reason = "运行未证明通过"
		}
		return out
	}
	for i := len(history) - 1; i >= 0; i-- {
		if ev := history[i]; ev.Correction == nil && ev.Scope.CriterionID == criterion.ID && ev.Role == role {
			return AcceptanceStatus{State: "invalid", Evidence: &ev, Reason: "断言或验收条件变化，需重新验证"}
		}
	}
	return AcceptanceStatus{State: "unknown", Reason: "尚无本角色的独立证据"}
}

// Summary is a bounded rework context; proof bodies remain accessible by ID.
func (m AcceptanceMatrix) Summary() string {
	var out strings.Builder
	for _, item := range m.Items {
		fmt.Fprintf(&out, "%s: %s; dev=%s; review=%s", item.ID, item.Assertion, item.Development.State, item.Review.State)
		for _, status := range []AcceptanceStatus{item.Development, item.Review} {
			if status.Evidence != nil {
				fmt.Fprintf(&out, " [%s:comment=%d run=%s]", status.Evidence.Role, status.Evidence.SourceCommentID, status.Evidence.RunID)
			}
		}
		out.WriteByte('\n')
	}
	if m.UnpreparedDescriptionItems > 0 {
		fmt.Fprintf(&out, "描述中 %d 条验收项未自动登记（长度或容量限制），仍以原描述为准。\n", m.UnpreparedDescriptionItems)
	}
	return out.String()
}
