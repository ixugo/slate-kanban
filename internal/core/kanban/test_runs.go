package kanban

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// 独立行约定只接收脱敏标识，原始命令、路径和日志都不进入检查点。
// 每条评论最多四个长测，给现有扩展标记留空间。卡面最多列十个命令，完整统计按卡查询。
const maxTestLines = 4
const maxTestNames = 10
const testPrefix = "Slate test:"
const testExtKey = "test_runs"

// TestReceiptLabelPattern and TestReceiptRevisionPattern are shared by the
// advertised role schema and the authoritative checkpoint parser.
const TestReceiptLabelPattern = `^[A-Za-z0-9][A-Za-z0-9_.-]{0,47}$`
const TestReceiptRevisionPattern = `^[a-f0-9]{40}([a-f0-9]{24})?$`

var testToken = regexp.MustCompile(TestReceiptLabelPattern)

// TestRun 是一次真实运行的自报记录。成功状态也需要回查原始证据。
type TestRun struct {
	AcceptanceClaimVersion int64  `json:"acceptance_claim_version,omitempty"`
	AcceptanceRole         string `json:"acceptance_role,omitempty"`
	AcceptanceFingerprint  string `json:"acceptance_fingerprint,omitempty"`
	Desktop                bool   `json:"desktop,omitempty"`
	CardID                 int64  `json:"card_id,omitempty"`
	EngineerID             int64  `json:"engineer_id,omitempty"`
	Agent                  string `json:"agent,omitempty"`
	Iteration              int    `json:"iteration,omitempty"`
	StartMS                int64  `json:"start_ms,omitempty"`
	DurationMS             int64  `json:"duration_ms,omitempty"`
	ID                     string `json:"id"`
	Revision               string `json:"revision"`
	Environment            string `json:"environment"`
	Command                string `json:"command"`
	Scope                  string `json:"scope"`
	Start                  int64  `json:"start"`
	End                    int64  `json:"end"`
	State                  string `json:"state"`
	Exit                   string `json:"exit"`
	Intent                 string `json:"intent"`
	Evidence               string `json:"evidence"`
	CommentID              int64  `json:"comment_id"`
}

// TestReport 分开累计命令工作量和真实时间，未结束的记录只列状态。
type TestReport struct {
	Runs          []TestRun        `json:"runs"`
	ByCommand     map[string]int64 `json:"command_seconds"`
	Span          int64            `json:"span_seconds"`
	Overlap       int64            `json:"overlap_seconds"`
	Duplicates    int              `json:"duplicates"`
	Reruns        int              `json:"reruns"`
	DuplicateRate float64          `json:"duplicate_rate"`
}

// parseTestRun 校验固定字段、时间和退出码，避免把中断或缺少结果当作成功。
func parseTestRun(line string) (TestRun, error) {
	p := strings.Fields(line)
	if len(p) != 11 || !fullCommit.MatchString(p[1]) || (p[9] != "normal" && p[9] != "rerun") {
		return TestRun{}, invalidf("测试记录需提供完整提交、运行标识、环境、命令、范围、起止时间、状态、退出码、意图和证据标识")
	}
	for _, i := range []int{0, 2, 3, 4, 10} {
		if !testToken.MatchString(p[i]) {
			return TestRun{}, invalidf("测试标识必须以字母或数字开头，只用字母、数字、点、短横线和下划线，最长 48 字符")
		}
	}
	start, e1 := strconv.ParseUint(p[5], 10, 34)
	end, e2 := strconv.ParseUint(p[6], 10, 34)
	if e1 != nil || e2 != nil || start == 0 || (p[7] == "running" && end != 0) || (p[7] != "running" && end < start) {
		return TestRun{}, invalidf("请检查测试起止 Unix 秒，运行中结束时间填 0")
	}
	code, err := strconv.ParseUint(p[8], 10, 8)
	switch p[7] {
	case "passed":
		if p[8] != "0" {
			return TestRun{}, invalidf("通过的测试退出码必须为 0")
		}
	case "failed":
		if err != nil || code == 0 {
			return TestRun{}, invalidf("失败的测试退出码应为 1 到 255")
		}
	case "running", "interrupted":
		if p[8] != "-" {
			return TestRun{}, invalidf("运行中或中断的测试退出码填 -")
		}
	default:
		return TestRun{}, invalidf("未知测试状态")
	}
	return TestRun{ID: p[0], Revision: p[1], Environment: p[2], Command: p[3], Scope: p[4], Start: int64(start), End: int64(end), State: p[7], Exit: p[8], Intent: p[9], Evidence: p[10]}, nil
}

// TestReceipt is the model-facing structured description of one actual
// observed test checkpoint; no scheduler/identity/proof fields can be supplied.
type TestReceipt struct {
	ID          string `json:"id"`
	Revision    string `json:"revision"`
	Environment string `json:"environment"`
	Command     string `json:"command"`
	Scope       string `json:"scope"`
	Start       int64  `json:"start"`
	End         int64  `json:"end"`
	State       string `json:"state"`
	Exit        string `json:"exit"`
	Intent      string `json:"intent"`
	Evidence    string `json:"evidence"`
}

// TestReceiptLine renders an exact legacy-compatible line, checked by the
// authoritative parser. Reject whitespace in individual token fields instead
// of accidentally allowing adjacent fields to be shifted or injected.
func TestReceiptLine(r TestReceipt) (string, error) {
	if err := ValidateTestReceiptFields(r); err != nil {
		return "", err
	}
	raw := fmt.Sprintf("%s %s %s %s %s %d %d %s %s %s %s", r.ID, r.Revision, r.Environment, r.Command, r.Scope, r.Start, r.End, r.State, r.Exit, r.Intent, r.Evidence)
	if _, err := parseTestRun(raw); err != nil {
		return "", err
	}
	return testPrefix + " " + raw, nil
}

// ValidateTestReceiptFields validates typed fields with actionable, redacted
// diagnostics. Values may contain copied commands or secrets: never include
// them in errors. Legacy text parsing retains its original rules.
func ValidateTestReceiptFields(r TestReceipt) error {
	if problems := TestReceiptFieldProblems(r); len(problems) > 0 {
		return invalidf("%s", strings.Join(problems, "; "))
	}
	return nil
}

// TestReceiptFieldProblems returns every invalid field so one correction can
// fix them together. Every diagnostic begins with a trusted field name.
func TestReceiptFieldProblems(r TestReceipt) []string {
	var problems []string
	for _, field := range []struct{ name, value string }{{"id", r.ID}, {"environment", r.Environment}, {"command", r.Command}, {"scope", r.Scope}, {"evidence", r.Evidence}} {
		if !testToken.MatchString(field.value) {
			problems = append(problems, field.name+": use a single sanitized label (1–48 ASCII letters/digits, dot, hyphen, underscore; starts with letter/digit), not a full command, path or prose")
		}
	}
	if !fullCommit.MatchString(r.Revision) {
		problems = append(problems, "revision: use the actual full lowercase Git SHA (40 or 64 hex characters)")
	}
	if r.Intent != "normal" && r.Intent != "rerun" {
		problems = append(problems, "intent: must be normal or rerun")
	}
	if r.State != "running" && r.State != "passed" && r.State != "failed" && r.State != "interrupted" {
		problems = append(problems, "state: must be running, passed, failed or interrupted")
	}
	if r.Start <= 0 || r.Start >= 1<<34 {
		problems = append(problems, "start: must be positive Unix seconds within 34 bits")
	}
	if r.End < 0 || r.End >= 1<<34 || r.State == "running" && r.End != 0 || r.State != "running" && r.End < r.Start {
		problems = append(problems, "end: must be Unix seconds not before start (0 only for running)")
	}
	switch r.State {
	case "passed":
		if r.Exit != "0" {
			problems = append(problems, "exit: passed requires string 0")
		}
	case "failed":
		code, err := strconv.ParseUint(r.Exit, 10, 8)
		if err != nil || code == 0 {
			problems = append(problems, "exit: failed requires a decimal string from 1 to 255")
		}
	case "running", "interrupted":
		if r.Exit != "-" {
			problems = append(problems, "exit: running or interrupted requires string -")
		}
	}
	return problems
}

// ValidateTestReceiptLines checks syntax and, when history is supplied, uses the
// same merge rule as the comment transaction. It never records a test.
func ValidateTestReceiptLines(summary string, comments ...*Comment) error {
	var runs map[string]TestRun
	n := 0
	parts := strings.Split(summary, "\n")
	for _, i := range plainCommentLines(parts) {
		line := strings.TrimSpace(parts[i])
		if !strings.HasPrefix(line, testPrefix) {
			continue
		}
		n++
		if n > maxTestLines {
			return invalidf("每条评论最多记录 4 个长测，请拆分记录")
		}
		r, err := parseTestRun(strings.TrimSpace(strings.TrimPrefix(line, testPrefix)))
		if err != nil {
			return err
		}
		if runs == nil {
			runs, err = recoverTestRuns(comments)
			if err != nil {
				return fmt.Errorf("读取已有测试记录失败: %w", err)
			}
		}
		if err := mergeTestRun(runs, r); err != nil {
			return err
		}
	}
	return nil
}

// sameTest 标识相同条件的运行，区分不同提交、测试环境和范围。
func (r TestRun) sameTest() [4]string {
	return [4]string{r.Revision, r.Environment, r.Command, r.Scope}
}

// mergeTestRun 允许同一运行幂等重报或从运行中转为终态，禁止覆盖已结束的结果。
func mergeTestRun(runs map[string]TestRun, r TestRun) error {
	if old, ok := runs[r.ID]; ok {
		if old.sameTest() != r.sameTest() || old.Start != r.Start || old.Intent != r.Intent || old.Evidence != r.Evidence ||
			(old.State != "running" && (old.State != r.State || old.Exit != r.Exit || old.End != r.End)) {
			return invalidf("测试运行编号 %s 已使用；仅为本次不同的真实运行使用唯一编号，保留原测试结果和证据", r.ID)
		}
	}
	runs[r.ID] = r
	return nil
}

// buildTestReport 按评论顺序恢复检查点，再按起始时间统计，耗时 O(评论字节数 + n log n)。
func recoverTestRuns(comments []*Comment) (map[string]TestRun, error) {
	runs := map[string]TestRun{}
	for _, c := range comments {
		if !strings.Contains(c.Ext, `"test_runs"`) || c.AuthorKind != string(ActorAgent) {
			continue
		}
		var meta struct {
			Lines []string `json:"test_runs"`
		}
		if err := json.Unmarshal([]byte(c.Ext), &meta); err != nil {
			return nil, err
		}
		for _, line := range meta.Lines {
			r, err := parseTestRun(line)
			if err != nil {
				return nil, err
			}
			r.CommentID = c.ID
			if err := mergeTestRun(runs, r); err != nil {
				return nil, err
			}
		}
	}
	return runs, nil
}

func buildTestReport(comments []*Comment) (TestReport, error) {
	runs, err := recoverTestRuns(comments)
	if err != nil {
		return TestReport{}, err
	}
	return summarizeRuns(runs), nil
}

// summarizeRuns 用区间并集扣除空闲时间，重叠秒数是各命令累计秒数减去并集。
func summarizeRuns(runs map[string]TestRun) TestReport {
	out := TestReport{Runs: make([]TestRun, 0, len(runs)), ByCommand: map[string]int64{}}
	for _, r := range runs {
		out.Runs = append(out.Runs, r)
	}
	slices.SortFunc(out.Runs, func(a, b TestRun) int {
		if a.Start == b.Start {
			return strings.Compare(a.ID, b.ID)
		}
		return cmp.Compare(a.Start, b.Start)
	})
	seen := map[[4]string]bool{}
	var first, last int64
	for _, r := range out.Runs {
		if r.Intent == "rerun" {
			out.Reruns++
		} else if seen[r.sameTest()] {
			out.Duplicates++
		}
		seen[r.sameTest()] = true
		if r.End == 0 {
			continue
		}
		if first == 0 {
			first = r.Start
		}
		out.ByCommand[r.Command] += r.End - r.Start
		out.Overlap += max(0, min(last, r.End)-r.Start)
		last = max(last, r.End)
	}
	out.Span = last - first
	if len(out.Runs) > 0 {
		out.DuplicateRate = float64(out.Duplicates) / float64(len(out.Runs))
	}
	return out
}

// CardTestRuns 从卡片重新构造统计，不依赖调度进程的内存状态。
func (c Core) CardTestRuns(ctx context.Context, id int64) (TestReport, error) {
	detail, err := c.GetCardDetail(ctx, id)
	if err != nil {
		return TestReport{}, err
	}
	report, err := buildTestReport(detail.Comments)
	if err != nil {
		return TestReport{}, err
	}
	timed, err := c.store.TimedTest().ListByCard(ctx, id)
	if err != nil {
		return TestReport{}, wrapDB("读取测试计时", err)
	}
	all := map[string]TestRun{}
	for _, r := range report.Runs {
		all[r.ID] = r
	}
	for _, row := range timed {
		r := row.Run
		// 服务重启或原领取已结束时，数据库记录不能单独证明进程仍在执行。
		if r.State == "running" && (row.Session != c.clockSession || !detail.ClaimActive || detail.ClaimedBy != r.Agent || detail.ClaimEngineerID != r.EngineerID || detail.Iteration != r.Iteration || detail.Version != r.AcceptanceClaimVersion) {
			r.State = "unknown"
		}
		all[row.ID] = r
	}
	return summarizeRuns(all), nil
}

// recordTestRuns 复用评论事务保留完整提交，卡面只显示前六位和脱敏统计。
func (u *unit) recordTestRuns(ctx context.Context, actor Actor, card *Card, body, ext string) (string, string, error) {
	if !actor.IsAgent() || !strings.Contains(body, testPrefix) {
		return body, ext, nil
	}
	var lines []string
	parts := strings.Split(body, "\n")
	first := -1
	for _, i := range plainCommentLines(parts) {
		line := strings.TrimSpace(parts[i])
		if !strings.HasPrefix(line, testPrefix) {
			continue
		}
		if card.ClaimedBy != actor.Name || !claimActive(card, u.now()) {
			return "", "", ErrNotHolder
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, testPrefix))
		r, err := parseTestRun(raw)
		if err != nil {
			return "", "", err
		}
		if len(lines) >= maxTestLines {
			return "", "", invalidf("每条评论最多记录 4 个长测，请拆分记录")
		}
		lines = append(lines, strings.Join(strings.Fields(raw), " "))
		fields := strings.Fields(raw)
		fields[1] = r.Revision[:6]
		parts[i] = testPrefix + " " + strings.Join(fields, " ")
		if first < 0 {
			first = i
		}
	}
	if len(lines) == 0 {
		return body, ext, nil
	}
	ext, err := testRunExt(lines, ext)
	if err != nil {
		return "", "", err
	}
	stats, err := u.testRunSummary(ctx, card.ID, ext)
	if err != nil {
		return "", "", err
	}
	parts[first] = stats + "\n\n" + parts[first]
	body = strings.Join(parts, "\n")
	return body, ext, checkText("评论内容", body, 1, maxCommentLen)
}

// testRunExt 合并桌面和审核已有标记，避免覆盖交接凭证。
func testRunExt(lines []string, ext string) (string, error) {
	fields := map[string]json.RawMessage{}
	if ext != "" {
		if err := json.Unmarshal([]byte(ext), &fields); err != nil {
			return "", err
		}
	}
	encoded, err := json.Marshal(lines)
	if err != nil {
		return "", err
	}
	fields[testExtKey] = encoded
	data, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	ext = string(data)
	if err := checkCommentExt(ext); err != nil {
		return "", err
	}
	return ext, nil
}

// testRunSummary 在卡片上附上本次统计，保留正文末尾的审批行。
func (u *unit) testRunSummary(ctx context.Context, id int64, ext string) (string, error) {
	comments, err := u.comment.ListByCard(ctx, id)
	if err != nil {
		return "", wrapDB("读取测试检查点", err)
	}
	report, err := buildTestReport(append(comments, &Comment{AuthorKind: string(ActorAgent), Ext: ext}))
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(report.ByCommand))
	for name, seconds := range report.ByCommand {
		names = append(names, fmt.Sprintf("%s %ds", name, seconds))
	}
	slices.Sort(names)
	if len(names) > maxTestNames {
		names = append(names[:maxTestNames], "其余见 get_test_runs")
	}
	stats := fmt.Sprintf("**测试统计** 累计 %d 次，重复 %.1f%%，主动复跑 %d 次，已结束跨度 %ds，并行重叠 %ds。%s", len(report.Runs), report.DuplicateRate*100, report.Reruns, report.Span, report.Overlap, strings.Join(names, "、"))
	return stats, nil
}
