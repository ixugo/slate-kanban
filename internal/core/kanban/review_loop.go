package kanban

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"slices"
	"strings"
)

// ReviewLoopState is stored on the card, independent of folded comments.
type ReviewLoopState struct {
	Signature string         `json:"signature"`
	Count     int            `json:"count"`
	Counts    map[string]int `json:"counts,omitempty"`
	Blocked   bool           `json:"blocked,omitempty"`
	Evidence  []string       `json:"evidence,omitempty"`
	// Total is a card-wide budget; changing failure signatures and adding evidence never reset it.
	Total                int                     `json:"total,omitzero"`
	ReviewerID           int64                   `json:"reviewer_id,omitzero"`
	Profile              *ReviewGuardProfile     `json:"profile,omitempty"`
	GuardPending         bool                    `json:"guard_pending,omitzero"`
	GuardAttempts        int                     `json:"guard_attempts,omitzero"`
	GuardLeaseVersion    int64                   `json:"guard_lease_version,omitzero"`
	Targets              []ReworkItem            `json:"targets,omitempty"`
	Decision             *ReviewGuardDecision    `json:"decision,omitempty"`
	Validation           *ValidationGuardFailure `json:"validation_guard,omitempty"`
	DecisionFingerprints []string                `json:"decision_fingerprints,omitempty"`
}

func (c *Card) ReviewLoopBlocked() bool {
	return c.ReviewLoop != nil && (c.ReviewLoop.Blocked || c.ReviewLoop.GuardPending)
}

func reviewFingerprint(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func normalizedFailureText(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(canonicalReplyEvidence(text)), " "))
}

func failedReviewSignatures(body string, typed []ReworkItem, stableKeys []string) ([]string, error) {
	items := typed
	if items == nil {
		var err error
		items, err = parseReviewBlockers(body)
		if err != nil {
			return nil, err
		}
	}
	var keys []string
	if stableKeys != nil {
		if len(stableKeys) != len(items) || len(stableKeys) == 0 {
			return nil, invalidf("故障特征键须与阻塞项一一对应")
		}
		for _, key := range stableKeys {
			if err := checkLine("稳定故障特征键", key, 1, 128); err != nil {
				return nil, err
			}
			key = normalizedFailureText(key)
			if key == "" {
				return nil, invalidf("稳定故障特征键不能为空")
			}
			keys = append(keys, key)
		}
	} else {
		for _, item := range items {
			keys = append(keys, normalizedFailureText(item.Text))
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	historical := make([]string, 0, len(keys))
	for _, key := range keys {
		historical = append(historical, reviewFingerprint(key))
	}
	// No blocker means unknown; avoid inferring repetitions from arbitrary prose.
	return historical, nil
}

// prepareFailedReview links existing prerequisite cards without touching their
// contents, then updates the consecutive failure tracker in the same move tx.
func (u *unit) prepareFailedReview(ctx context.Context, actor Actor, card *Card, rows []*Comment, round int, reason, body string, f *FailedReview) (string, error) {
	newDependency := false
	newUnfinished := false
	if len(f.DependencyIDs) > 0 {
		ids, err := normalizeWaitsOn(append(slices.Clone(card.WaitsOn), f.DependencyIDs...))
		if err != nil {
			return "", err
		}
		if err = u.checkWaitsOn(ctx, card.BoardID, card.ID, ids); err != nil {
			return "", err
		}
		before := *card
		newDependency = !slices.Equal(ids, card.WaitsOn)
		if newDependency {
			card.WaitsOn = ids
			ix, err := u.boardIndex(ctx, card.BoardID)
			if err != nil {
				return "", err
			}
			newUnfinished = slices.ContainsFunc(unfinishedDeps(card, ix.cards, ix.doneCols), func(dep *Card) bool {
				return !slices.Contains(before.WaitsOn, dep.ID)
			})
			if err = u.emitCardUpdates(ctx, actor, card, []string{"waits_on"}, 0, &before); err != nil {
				return "", err
			}
		}
	}
	keys, err := failedReviewSignatures(body, f.Blockers, f.FailureKeys)
	if err != nil {
		return "", err
	}
	evidence := strings.TrimSpace(f.RootCauseEvidence)
	proof, err := u.newRootCauseProof(ctx, actor, card, rows, evidence, f.RootCauseTestID)
	if err != nil {
		return "", err
	}
	loop := &ReviewLoopState{
		Signature: reviewFingerprint(strings.Join(keys, "\x00")),
		Counts:    make(map[string]int, len(keys)),
		Total:     round, ReviewerID: card.ClaimEngineerID, Profile: f.GuardProfile,
	}
	previous := card.ReviewLoop
	if previous != nil {
		loop.Evidence = slices.Clone(previous.Evidence)
		loop.Total = max(round, previous.Total+1)
		loop.DecisionFingerprints = slices.Clone(previous.DecisionFingerprints)
	}
	loop.Targets = slices.Clone(f.Blockers)
	if loop.Targets == nil {
		loop.Targets, err = parseReviewBlockers(body)
		if err != nil {
			return "", err
		}
	}
	newProof := proof != "" && !slices.Contains(loop.Evidence, proof)
	if newProof {
		loop.Evidence = append(loop.Evidence, proof)
		body += "\n\n审查报告的新增根因定位证据（本轮测试 " + f.RootCauseTestID + "）：" + evidence
	}
	if len(f.FailureKeys) > 0 {
		body += "\n\n稳定故障特征键：" + strings.Join(f.FailureKeys, "、")
	}
	for _, key := range keys {
		count := 1
		if previous != nil && !newProof && !newUnfinished {
			count += previous.Counts[key]
		}
		loop.Counts[key] = count
		loop.Count = max(loop.Count, count)
	}
	// The third real return is the final unguarded recovery round even if
	// the failure signature changed. The next true failed review freezes normal work.
	loop.GuardPending = loop.Total >= 4
	loop.Blocked = loop.GuardPending
	if loop.Total == 3 {
		body += "\n\nSlate：累计三次真实审查失败。下一轮只针对当前阻塞项形成根因复盘和定向验收矩阵；先复现并验证原因，不得把猜测写成证据，不重做已经验证的无关事项。第四次真实审查失败由独立调度守卫判断。"
	} else if loop.GuardPending {
		body += fmt.Sprintf("\n\nSlate：累计 %d 次真实审查失败；已冻结常规派发，等待独立调度守卫的结构化决定。", loop.Total)
	}
	if err = ValidateFailedReviewReceiptWithBlockers(body, reason == "correction", f.Blockers); err != nil {
		return "", err
	}
	card.ReviewLoop = loop
	return body, nil
}

// ValidateReviewRootCauseProof checks the optional loop-reset evidence before
// a structured receipt is staged, while the exact review session can correct
// its fields. The move transaction repeats newRootCauseProof unchanged in scope.
func (c Core) ValidateReviewRootCauseProof(ctx context.Context, actor Actor, expected *CardDetail, evidence, testID string) error {
	if strings.TrimSpace(evidence) == "" && testID == "" {
		return nil
	}
	if err := requireAgent(actor); err != nil {
		return err
	}
	return c.run(ctx, expected.BoardID, func(u *unit) error {
		card, err := u.loadCard(ctx, expected.BoardID, expected.ID)
		if err != nil {
			return err
		}
		if card.Version != expected.Version || card.ClaimEngineerID != expected.ClaimEngineerID || card.ColumnID != expected.ColumnID {
			return ErrCardVersionConflict
		}
		if !claimActive(card, u.now()) || card.ClaimedBy != actor.Name {
			return ErrNotHolder
		}
		role, err := acceptanceRole(ctx, u, card)
		if errors.Is(err, ErrInvalidInput) || err == nil && role != EngineerReview {
			return ErrNotHolder
		}
		if err != nil {
			return err
		}
		rows, err := u.comment.ListByCard(ctx, card.ID)
		if err != nil {
			return wrapDB("读取审查证据", err)
		}
		_, err = u.newRootCauseProof(ctx, actor, card, rows, strings.TrimSpace(evidence), testID)
		return err
	})
}

// Only a completed server-timed run can corroborate a new root-cause
// observation. The model may describe a diagnosis, but its prose, test token,
// revision, and caller-chosen labels do not establish a new source by themselves.
func (u *unit) newRootCauseProof(ctx context.Context, actor Actor, card *Card, rows []*Comment, evidence, testID string) (string, error) {
	if evidence == "" && testID == "" {
		return "", nil
	}
	if evidence == "" || testID == "" {
		return "", invalidf("root_cause_evidence 与 root_cause_test_id 必须同时提供；没有实际新增根因定位测试时，两个字段都省略，并保留实际 failed 结论及阻塞证据")
	}
	if err := checkLine("root_cause_evidence", evidence, 1, maxReworkText); err != nil {
		return "", err
	}
	if len(testID) != 36 || uuid.Validate(testID) != nil {
		return "", invalidf("root_cause_test_id: 必须是 start_test_run 返回、由 finish_test_run 已完成的服务端运行 UUID，不是 tests[].id 自报标签；没有实际新增根因定位测试时省略 root_cause_test_id 和 root_cause_evidence，保留 failed 结论")
	}
	role, err := acceptanceRole(ctx, u, card)
	if err != nil {
		return "", err
	}
	if role != EngineerReview || !claimActive(card, u.now()) || card.ClaimedBy != actor.Name {
		return "", ErrNotHolder
	}
	row, err := u.timedTest.Find(ctx, card.ID, "", testID)
	if err != nil {
		return "", wrapDB("读取新增根因定位测试", err)
	}
	r := row.Run
	if row.ID == "" || row.ID != r.ID || row.CardID != card.ID || row.BoardID != card.BoardID || r.CardID != card.ID ||
		r.Agent != actor.Name || r.EngineerID != card.ClaimEngineerID || r.Iteration != card.Iteration || r.AcceptanceClaimVersion != card.Version ||
		r.StartMS < card.ColumnEnteredMS || r.StartMS <= 0 || r.End < r.Start ||
		(r.AcceptanceRole != "" && r.AcceptanceRole != EngineerReview) ||
		(r.State != "passed" && r.State != "failed") {
		return "", invalidf("root_cause_test_id: 必须引用本卡本轮当前审查工程师已完成的服务端计时测试 UUID；请核对 start_test_run/finish_test_run 返回的 id，勿用其他测试或自报标签。没有实际新增根因定位测试时省略 root_cause_test_id 和 root_cause_evidence，保留 failed 结论")
	}
	// For unscoped runs, one terminal outcome is at most one source; varying
	// labels, revisions, run IDs or exit codes cannot continuously reset a loop.
	// A validated observation for a human-defined stable criterion provides a
	// genuinely distinct source without trusting an agent-chosen test label.
	source := "unscoped"
	if r.AcceptanceFingerprint != "" {
		criteria, history, err := recoverAcceptance(rows)
		if err != nil {
			return "", err
		}
		for _, ev := range history {
			if ev.Correction != nil || ev.RunID != r.ID || ev.CardID != card.ID || ev.Role != EngineerReview || ev.Actor != actor.Name ||
				ev.EngineerID != card.ClaimEngineerID || ev.Iteration != card.Iteration || ev.Outcome != r.State {
				continue
			}
			fp, err := ev.Scope.fingerprint()
			if err != nil || !r.matchesAcceptanceFingerprint(fp) {
				continue
			}
			if !slices.ContainsFunc(criteria, func(c AcceptanceCriterion) bool {
				return c.ID == ev.Scope.CriterionID && c.Assertion == ev.Scope.Assertion
			}) {
				continue
			}
			if !slices.ContainsFunc(rows, func(c *Comment) bool {
				return c.ID == ev.SourceCommentID && c.AuthorKind == string(ActorAgent) &&
					c.Author == actor.Name && sourceDigest(c) == ev.SourceHash
			}) {
				continue
			}
			source = "criterion:" + ev.Scope.CriterionID
			break
		}
	}
	return reviewFingerprint("timed-root-cause/v1\x00" + source + "\x00" + r.State), nil
}
