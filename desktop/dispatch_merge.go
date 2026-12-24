package desktop

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

const (
	// reviewApproved 标记一条审查通过的评论，评论末尾带 "Slate review: 起点..已审提交" 审批行。
	// 合并失败后任务仍停在审查列，下次派发看到它就直接重试合并，不再重新审查。
	reviewApproved = "<!-- slate-desktop:review-approved -->"
	// mergeBlocked 标记桌面端写的"合并被挡住"说明。它只是提示，不改变审批是否有效。
	mergeBlocked = "<!-- slate-desktop:merge-blocked -->"
	// mergeConflictPrefix 标记"审批通过但合并冲突"的评论，后面跟当时项目分支的提交，以 " -->" 结尾。
	// 研发把分支变基到该提交之后，才算解决了冲突。
	mergeConflictPrefix = "<!-- slate-desktop:merge-conflict:"
	approvalLinePrefix  = "Slate review: "
	// integrateTimeout 是一次合并脚本的上限。合并一旦开始不跟随派发取消，避免留下半截状态，所以要有自己的超时。
	integrateTimeout = 5 * time.Minute
	// maxMergeReasonRunes 限制写进评论的失败原因长度，避免脚本或 Git 的长输出刷屏。
	maxMergeReasonRunes = 600
)

// approvalLineRE 匹配审批行，取出起点和已审提交各自的前六位。
var approvalLineRE = regexp.MustCompile(`(?m)^` + approvalLinePrefix + `([0-9a-f]{6})\.\.([0-9a-f]{6})$`)

// approvalLine 生成审批行。合并脚本凭这一行确认评论审的就是这段提交。
func approvalLine(base, head string) string {
	return approvalLinePrefix + base[:6] + ".." + head[:6]
}

// ownedTaskBranch 让预检和正式合并使用相同的任务分支归属规则。
func ownedTaskBranch(key, branch string) bool {
	return regexp.MustCompile(`^slate/` + regexp.QuoteMeta(strings.ToLower(key)) + `-[a-z0-9][a-z0-9-]*$`).MatchString(branch)
}

// reviewedMergeBase 判断审查通过的分支是否需要由桌面端合并，需要时返回审查范围的起点。
// 只有专属分支才合并。审查范围使用原目标和任务头的共同祖先。
// 分支没有领先的提交（例如只回复评论的任务，或已经合入）时不需要合并，返回 false。
func reviewedMergeBase(ctx context.Context, project, key, branch, head, target string) (string, bool, error) {
	if !ownedTaskBranch(key, branch) {
		if target != "" {
			return "", false, errors.New("task branch is not owned by this card")
		}
		return "", false, nil
	}
	base, err := gitOutput(ctx, project, "merge-base", "refs/heads/"+target, head)
	if err != nil {
		return "", false, err
	}
	ahead, err := gitOutput(ctx, project, "rev-list", "--count", base+".."+head)
	if err != nil {
		return "", false, err
	}
	return base, ahead != "0", nil
}

// approvalProof 绑定审批范围和验收要求，避免重新领取后沿用已经失效的结论。
func approvalProof(c *kanban.CardDetail, base, head string) string {
	return kanban.ReviewApprovalProof(c, base, head)
}

// validApproval 只解码审批标记和凭证，让同一评论中的测试记录等其他类型不影响合并。
type reviewApprovalFields struct {
	Marker   string `json:"desktop_marker,case:strict"`
	Proof    string `json:"proof,case:strict"`
	Feedback string `json:"dispatch_feedback,case:strict"`
}

func approvalFields(c *kanban.CardDetail, id int64) (reviewApprovalFields, *kanban.Comment) {
	for _, comment := range c.Comments {
		if comment.ID != id {
			continue
		}
		var fields reviewApprovalFields
		if json.Unmarshal([]byte(comment.Ext), &fields) == nil {
			return fields, comment
		}
		break
	}
	return reviewApprovalFields{}, nil
}

// Merge-blocked notices are operational and may be written by a different
// reviewer when recovering a durable receipt. They do not change requirements.
func approvalFeedback(c *kanban.CardDetail, reviewer string) string {
	return kanban.ReviewApprovalFeedback(c, reviewer)
}

func validApproval(c *kanban.CardDetail, id int64, base, head string) bool {
	fields, comment := approvalFields(c, id)
	return comment != nil && fields.Marker == reviewApproved && fields.Proof == approvalProof(c, base, head) &&
		(fields.Feedback == "" || fields.Feedback == approvalFeedback(c, comment.Author))
}

// pendingApproval 找出还没合并的审查通过评论。从最新的评论往回找：
// 新人工评论使审批失效，桌面端的阻断说明不影响审批；遇到别的桌面端标记
// （研发交接、重新审查、中断说明等）说明审批已经被后续流程取代，返回 false。
func pendingApproval(card *kanban.CardDetail) (id int64, base, head string, ok bool) {
	for i := len(card.Comments) - 1; i >= 0; i-- {
		comment := card.Comments[i]
		if comment.AuthorKind == string(kanban.ActorHuman) {
			return 0, "", "", false
		}
		if comment.AuthorKind != string(kanban.ActorAgent) {
			continue
		}
		switch commentMarker(comment) {
		case mergeBlocked:
			continue
		case reviewApproved:
			match := approvalLineRE.FindStringSubmatch(comment.Body)
			if match == nil {
				return 0, "", "", false
			}
			return comment.ID, match[1], match[2], true
		default:
			return 0, "", "", false
		}
	}
	return 0, "", "", false
}

// rebaseTarget 返回研发必须变基到的提交：任务被合并冲突退回、且之后还没有新的研发交接时有值。
// 研发改写了分支历史，原先"旧提交仍是祖先"的检查不再成立，改为检查这个提交是新分支的祖先。
func rebaseTarget(card *kanban.CardDetail) string {
	for i := len(card.Comments) - 1; i >= 0; i-- {
		comment := card.Comments[i]
		if comment.AuthorKind != string(kanban.ActorAgent) {
			continue
		}
		marker := commentMarker(comment)
		if marker == completedDevelopment {
			return ""
		}
		if tip, ok := strings.CutPrefix(marker, mergeConflictPrefix); ok {
			if tip, ok = strings.CutSuffix(tip, " -->"); ok {
				return tip
			}
		}
	}
	return ""
}

// completeReviewPassed 处理审查通过的结论：需要合并的分支先留下带审批行的评论再合并，
// 无代码任务保留技术结论并进入待用户验收。
func (d *dispatchRun) completeReviewPassed(ctx context.Context, job dispatchJob, card *kanban.CardDetail, reply dispatchReply, head, verifiedBase string, text desktopText, baseline **dispatchBlock, stopRenew func()) error {
	summary := reply.Summary
	if strings.HasPrefix(card.Branch, "slate/"+strings.ToLower(card.Key)+"-") {
		if err := checkIntegrationTarget(ctx, job.project, card); err != nil {
			return d.recordMergeFailure(ctx, job, err, text)
		}
	}
	base, merge, err := reviewedMergeBase(ctx, job.project, card.Key, card.Branch, head, card.TargetBranch)
	if err != nil {
		return d.recordDispatchFailure(ctx, job, err, text, baseline)
	}
	if !merge {
		if needsRepairCheck(card, false) {
			return d.recordMergeFailure(ctx, job, errors.New("上一次合并后验证失败，修正迭代需要提交修复后再验证"), text)
		}
		if ownedTaskBranch(card.Key, card.Branch) || card.BaseSHA != "" {
			return d.recordMergeFailure(ctx, job, errors.New("专属任务分支缺少合并回执，不能交付"), text)
		}
		// Finish clears our lease before reading the result. A heartbeat in
		// that gap would cancel the read after a successful handoff.
		stopRenew()
		_, err := d.core.FinishCardWithExt(ctx, job.actor(), job.id, kanban.FinishCardInput{NoCode: true, Summary: summary, Version: &card.Version, HumanDigest: kanban.HumanDigest(card.Comments), DispatchFeedbackDigest: kanban.DispatchFeedbackDigest(card.Comments, job.actor().Name)}, markerExt(completedReview))
		if err != nil {
			if current, changed := d.changedDuringRun(ctx, job, card); changed {
				return d.supersedeFormalRun(ctx, job, "", "", "", "", current, text)
			}
			return d.recordReviewRejected(ctx, job, err, text, baseline)
		}
		return nil
	}
	// Target can advance into a task ancestor while review is finishing.
	// Revalidate the SAME immutable review receipt against the new approval
	// range in this episode; no model, no tests repeated, and no stale proof.
	if verifiedBase != "" && base != verifiedBase {
		if err := verifyReceiptRegression(ctx, job.project, base, head, reply); err != nil {
			return d.recordReviewRejected(ctx, job, kanban.ErrInvalidInput.WithMsg("审查范围已变化，需更正回归证据声明："+err.Error()), text, baseline)
		}
	}
	// Resolve machine labels from the same actual approval range; never from
	// model claims or the historical card base.
	if reply.structured != nil {
		resolved, err := resolveRegressionEntries(ctx, job.project, base, head, reply.structured.Regression)
		if err != nil {
			return d.recordReviewRejected(ctx, job, kanban.ErrInvalidInput.WithMsg(err.Error()), text, baseline)
		}
		summary += "\n\n" + mcpapi.RegressionLines(resolved)
	}
	comment, err := d.core.AddFencedReviewApproval(ctx, job.actor(), job.id, summary+"\n\n"+approvalLine(base, head), card.Version, card.ClaimEngineerID, kanban.DispatchFeedbackDigest(card.Comments, job.actor().Name), base, head, true)
	if err != nil {
		if current, changed := d.changedDuringRun(ctx, job, card); changed {
			return d.supersedeFormalRun(ctx, job, "", "", "", "", current, text)
		}
		return d.recordReviewRejected(ctx, job, err, text, baseline)
	}
	return d.integrateApproved(ctx, job, comment.ID, base, head, text, card)
}

// resumeApproved 在任务带着未合并的审批回到审查列时，不重新审查，直接重试合并。
// 返回 false 表示审批已失效（分支又有了新提交），调用方应当走一次完整的重新审查。
func (d *dispatchRun) resumeApproved(ctx context.Context, job dispatchJob, card *kanban.CardDetail, text desktopText) (bool, error) {
	id, base6, head6, ok := pendingApproval(card)
	if !ok || card.Branch == "" {
		return false, nil
	}
	if err := checkIntegrationTarget(ctx, job.project, card); err != nil {
		return true, d.recordMergeFailure(ctx, job, err, text)
	}
	head, err := gitOutput(ctx, job.project, "rev-parse", "--verify", "refs/heads/"+card.Branch+"^{commit}")
	if err != nil || !strings.HasPrefix(head, head6) {
		return false, nil
	}
	base, merge, err := reviewedMergeBase(ctx, job.project, card.Key, card.Branch, head, card.TargetBranch)
	// 快进后任务 HEAD 可能已是目标的祖先。用审批中的原起点恢复回执，
	// 仍由完整 SHA 的审批证明和脚本中的持久化回执确认本次合入。
	if err == nil && !merge && base == head {
		base, err = gitOutput(ctx, job.project, "rev-parse", "--disambiguate="+base6)
	}
	if err != nil || !strings.HasPrefix(base, base6) || !validApproval(card, id, base, head) {
		return false, nil
	}
	// An old approval has no feedback fence. A squash/rebase can publish
	// the approved changes without making the original task HEAD an ancestor
	// of the target; use the durable receipt, not merge-base, to distinguish
	// that case from unpublished work.
	if fields, _ := approvalFields(card, id); fields.Feedback == "" {
		published, err := legacyPublishedReceipt(ctx, job.project, card, id, base, head)
		if err != nil {
			return true, d.recordMergeFailure(ctx, job, err, text)
		}
		if !published {
			return false, nil
		}
		// The script repeats the receipt check under its repository lock.
		// Losing or changing the receipt between these checks must never
		// turn recovery into a new publication.
		ctx = context.WithValue(ctx, publishedReceiptOnlyKey{}, true)
	}
	return true, d.integrateApproved(ctx, job, id, base, head, text, card)
}

// legacyPublishedReceipt is only a preflight for choosing recovery versus
// re-review. integrate.py remains the authoritative, locked receipt validator.
func legacyPublishedReceipt(ctx context.Context, project string, card *kanban.CardDetail, approval int64, base, head string) (bool, error) {
	common, err := gitOutput(ctx, project, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return false, err
	}
	path := filepath.Join(common, "slate-integrations", fmt.Sprintf("%d-%d.json", card.ID, approval))
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var receipt struct {
		CardID       int64  `json:"card_id"`
		Approval     int64  `json:"approval"`
		Key          string `json:"key"`
		Branch       string `json:"branch"`
		Base         string `json:"base"`
		ReviewedHead string `json:"reviewed_head"`
		TargetRef    string `json:"target_ref"`
		Head         string `json:"head"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return false, fmt.Errorf("invalid saved integration receipt: %w", err)
	}
	if receipt.CardID != card.ID || receipt.Approval != approval || receipt.Key != card.Key ||
		receipt.Branch != card.Branch || receipt.Base != base || receipt.ReviewedHead != head ||
		receipt.TargetRef != "refs/heads/"+card.TargetBranch || !fullGitID.MatchString(receipt.Head) {
		return false, errors.New("saved integration belongs to different review evidence")
	}
	_, err = gitOutput(ctx, project, "merge-base", "--is-ancestor", receipt.Head, receipt.TargetRef)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// integrateApproved 用内置脚本把审查过的提交合入原目标，再记录合并并等待用户验收。
// 合并不动用模型：脚本先将已审改动压成一条提交，再在临时工作树里执行 rebase，成功后才快进项目分支；
// 本地修改由脚本暂存并恢复，同文件改动先预演恢复，冲突时保留现场并报告。
// 提交有冲突时，把任务退回「进行中」，让研发变基并解决冲突，之后重新审查再合并。
func (d *dispatchRun) integrateApproved(ctx context.Context, job dispatchJob, approval int64, base, head string, text desktopText, expected *kanban.CardDetail) error {
	card, err := d.checkJob(ctx, job)
	if err != nil {
		return err
	}
	if expected.Version != card.Version || !sameDispatchFeedback(expected.Comments, card.Comments, job.actor().Name) {
		return d.supersedeFormalRun(ctx, job, "", "", "", "", card, text)
	}
	if err := checkIntegrationTarget(ctx, job.project, card); err != nil {
		return d.recordMergeFailure(ctx, job, err, text)
	}
	// 合并发布期间不能被取消打断，否则可能留下半截状态；脚本自带的回执保证重启后能续办。
	recheck := func() error {
		latest, err := d.checkJob(ctx, job)
		if err != nil {
			return err
		}
		if latest.Version != card.Version || !validApproval(latest, approval, base, head) {
			return errDispatchSuperseded
		}
		if current, _, _, ok := pendingApproval(latest); !ok || current != approval {
			return errDispatchSuperseded
		}
		return nil
	}
	output, err := d.checkedApply(ctx, job.project, card, mcpapi.MergeRequest{Approval: approval, Base: base, Head: head}, recheck)
	if err != nil {
		if errors.Is(err, errDispatchSuperseded) {
			if latest, checkErr := d.checkJob(ctx, job); checkErr == nil {
				return d.supersedeFormalRun(ctx, job, "", "", "", "", latest, text)
			}
			return err
		}
		return d.recordMergeFailure(ctx, job, err, text)
	}
	var receipt integrationReceipt
	if err := json.Unmarshal(output, &receipt); err != nil || len(receipt.MergedCommits) == 0 || len(receipt.Head) < 40 || len(receipt.Before) < 40 {
		return d.recordMergeFailure(ctx, job, errors.New("integration returned no merged commits"), text)
	}
	verification, repair, err := d.verifyIntegration(ctx, job, card, receipt, head)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errDispatchSuperseded) {
			// Publication already happened. Preserve the merge receipt and
			// open a repair iteration for the new feedback, not a stale delivery.
			repair = true
			verification = "合并后收到新的任务反馈，原审查结论不再覆盖，开启修正迭代。"
		} else {
			if _, checkErr := d.checkJob(ctx, job); checkErr != nil {
				return checkErr
			}
			body := text.dispatchMerged + "\n\n合并后验证中断，暂停交付。请检查脚本设置，修复后重启调度。\n\n" + err.Error()
			_, writeErr := d.core.AddCommentWithExt(ctx, job.actor(), job.id, body, markerExt(mergeBlocked))
			return errors.Join(err, writeErr)
		}
	}
	// Once Git integration succeeds, finish recording its receipt even if the
	// dispatcher was stopped. Cancellation after the transaction must not prevent
	// the detail read or cleanup of the already merged worktree.
	finalize, stopFinalize := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stopFinalize()
	input := kanban.FinishCardInput{
		HumanDigest: kanban.HumanDigest(card.Comments), DispatchFeedbackDigest: kanban.DispatchFeedbackDigest(card.Comments, job.actor().Name), Summary: text.dispatchMerged + "\n\n" + verification, MergedCommits: receipt.MergedCommits, Version: &card.Version,
	}
	if len(receipt.SharedPaths) > 0 {
		input.Summary += fmt.Sprintf("\n\n目标分支与任务共同修改的文件（最多十项，已变基）%q", receipt.SharedPaths)
	}
	marker := completedReview
	if repair {
		if job.flow.dev <= 0 {
			return errors.New("missing repair column")
		}
		input.VerificationRepairColumn = job.flow.dev
		input.Summary += fmt.Sprintf("\n\n`%s` @ %s → `%s`", card.Branch, card.BaseSHA, card.TargetBranch)
		marker = verificationFailed
	}
	merged, err := d.core.FinishCardWithExt(finalize, job.actor(), job.id, input, markerExt(marker))
	if errors.Is(err, kanban.ErrCardVersionConflict) {
		current, checkErr := d.checkJob(finalize, job)
		if checkErr == nil && current.Branch == card.Branch && current.TargetBranch == card.TargetBranch && current.BaseSHA == card.BaseSHA && current.Iteration == card.Iteration &&
			(current.Version != card.Version || !sameDispatchFeedback(card.Comments, current.Comments, job.actor().Name)) {
			// A new comment or requirement landed after the reviewed Git
			// publication. Do not undo the Git commit or falsely deliver.
			// Atomically record the actual receipt and restart development.
			repair = true
			input.Version = &current.Version
			input.HumanDigest = kanban.HumanDigest(current.Comments)
			input.DispatchFeedbackDigest = kanban.DispatchFeedbackDigest(current.Comments, job.actor().Name)
			input.VerificationRepairColumn = job.flow.dev
			input.Summary += "\n\n合并后新增任务反馈，保留已合入提交并开启修正迭代，不判交付。"
			merged, err = d.core.FinishCardWithExt(finalize, job.actor(), job.id, input, markerExt(verificationFailed))
		}
	}
	if err != nil {
		return d.recordMergeFailure(finalize, job, fmt.Errorf("integrated Git commit but handoff rejected: %w", err), text)
	}
	if repair {
		// Keep the original branch. Only free an unchanged, clean checkout.
		if dir, e := dispatchExistingWorktree(finalize, job.project, card.Key, card.Branch); e == nil {
			tip, e := gitOutput(finalize, dir, "rev-parse", "HEAD")
			status, se := gitOutput(finalize, dir, "status", "--porcelain", "--ignored", "--untracked-files=all")
			if e == nil && tip == head && se == nil && status == "" {
				if _, e = gitOutput(finalize, job.project, "worktree", "remove", "--", dir); e != nil {
					slog.Warn("repair checkout retained", "error", e)
				}
			}
		}
		return nil
	}
	d.cleanupMerged(finalize, job, merged)
	return nil
}

// cleanupMerged 在合并记入看板后清理任务工作树和分支。清理失败不影响已完成的合并，
// 卡片详情里的清理入口会显示阻断原因，并支持重试，所以这里只记日志。
func (d *dispatchRun) cleanupMerged(ctx context.Context, job dispatchJob, card *kanban.CardDetail) {
	cleanupFinishedCard(ctx, d.core, job.project, card)
}

// recordMergeFailure 处理合并失败：冲突时退回研发，其余情况在卡片上留下原因并保留审查状态。
// 返回的错误会让调度器暂停这张任务，直到任务有新的变化。
func (d *dispatchRun) recordMergeFailure(ctx context.Context, job dispatchJob, cause error, text desktopText) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	card, err := d.checkJob(ctx, job)
	if err != nil {
		return errors.Join(cause, err)
	}
	if isMergeConflict(cause) {
		// 冲突是正常流转而不是故障：退回研发后由研发自动接手，不暂停这张任务。
		return d.returnConflictToDevelopment(ctx, job, text, card.TargetBranch, cause)
	}
	reason := cause.Error()
	if runes := []rune(reason); len(runes) > maxMergeReasonRunes {
		reason = string(runes[:maxMergeReasonRunes])
	}
	_, err = d.core.AddCommentWithExt(ctx, job.actor(), job.id, fmt.Sprintf(text.dispatchMergeBlocked, reason), markerExt(mergeBlocked))
	return errors.Join(cause, err)
}

// isMergeConflict 判断脚本失败是否因为 rebase 冲突。
func isMergeConflict(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "rebase conflict:")
}

// returnConflictToDevelopment 记下项目分支当前的提交并把任务退回「进行中」，
// 研发据此把分支变基过去解决冲突，交接后会重新审查。
func (d *dispatchRun) returnConflictToDevelopment(ctx context.Context, job dispatchJob, text desktopText, name string, cause error) error {
	tip, err := gitOutput(ctx, job.project, "rev-parse", "--verify", "refs/heads/"+name+"^{commit}")
	if err != nil {
		return err
	}
	body := fmt.Sprintf(text.dispatchMergeConflict, name, tip[:12])
	if _, detail, ok := strings.Cut(cause.Error(), "rebase conflict: "); ok {
		paths, _, _ := strings.Cut(detail, "\n")
		var files []string
		if json.Unmarshal([]byte(paths), &files) == nil && len(files) > 0 {
			body += fmt.Sprintf("\n\n冲突文件（最多十项）%q", files)
		}
	}
	if _, err := d.core.AddCommentWithExt(ctx, job.actor(), job.id, body, markerExt(mergeConflictPrefix+tip+" -->")); err != nil {
		return err
	}
	_, err = d.core.MoveCard(ctx, job.actor(), job.id, kanban.MoveCardInput{ColumnID: job.flow.dev, Top: true, ReturnReason: "merge"})
	return err
}
