package kanban

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ScheduleModeCard     = "card"
	ScheduleModeScript   = "script"
	ScheduleModeFunction = "function"
	ScheduleModeAgent    = "agent"
	scheduleOutputLimit  = 256 << 10
	scheduleScriptLimit  = 64 << 10
)

// ScheduleContract is immutable once its recipe has been proposed. It is
// evaluated independently of the executor's exit code or self-reported status.
type ScheduleContract struct {
	RequiredFields []string `json:"required_fields,omitempty"`
	TrueField      string   `json:"true_field,omitempty"`
	ItemsField     string   `json:"items_field,omitempty"`
	MinItems       int      `json:"min_items,omitempty"`
	FreshnessField string   `json:"freshness_field,omitempty"`
	MaxAgeSeconds  int      `json:"max_age_seconds,omitempty"`
	ReportField    string   `json:"report_field,omitempty"`
}

// ScheduleRecipeInput describes one bounded, user-reviewable local activity.
// Functions are registered by Slate; no remote method, headers or shell text
// are accepted as runtime inputs. For scripts the human approves exact bytes.
type ScheduleRecipeInput struct {
	BoardID         int64            `json:"board_id"`
	Name            string           `json:"name"`
	Kind            string           `json:"kind" jsonschema:"script 或 function 或 agent"`
	ScriptPath      string           `json:"script_path,omitempty" jsonschema:"项目内的相对 .py/.js/.sh 文件路径"`
	Function        string           `json:"function,omitempty" jsonschema:"json_file 或 https_json"`
	Source          string           `json:"source,omitempty" jsonschema:"json_file 的项目内相对路径，或 https_json 的明确 HTTPS 地址"`
	Contract        ScheduleContract `json:"contract" gorm:"serializer:json;type:text"`
	AllowRepair     bool             `json:"allow_repair"`
	TimeoutSeconds  int              `json:"timeout_seconds"`
	MaxAttempts     int              `json:"max_attempts"`
	RepairRunID     int64            `json:"repair_run_id,omitempty"`
	CandidateSource string           `json:"candidate_source,omitempty" gorm:"-" jsonschema:"仅修复卡领取者可提交候选脚本内容，待用户审核和独立试跑"`
}

type ScheduleRecipe struct {
	ID                  int64 `json:"id" gorm:"primaryKey"`
	ScheduleRecipeInput `gorm:"embedded"`
	ProjectPath         string     `json:"project_path"`
	ScriptDigest        string     `json:"script_digest,omitempty"`
	ResolvedRoot        string     `json:"resolved_root,omitempty"`
	ScriptSnapshot      []byte     `json:"-"`
	CreatedBy           string     `json:"created_by"`
	CreatedAt           time.Time  `json:"created_at"`
	ApprovedBy          string     `json:"approved_by,omitempty"`
	ApprovedAt          *time.Time `json:"approved_at,omitempty"`
	TestPassed          *bool      `json:"test_passed"`
	TestedAt            *time.Time `json:"tested_at,omitempty"`
	TestError           string     `json:"test_error,omitempty"`
	TestEvidence        []string   `json:"test_evidence,omitempty" gorm:"serializer:json;type:text"`
}

type RecipeDetail struct {
	ScheduleRecipe
	Script string `json:"script,omitempty"`
}

func validateContract(c ScheduleContract) error {
	if len(c.RequiredFields) > 20 || len(c.TrueField) > 200 || len(c.ItemsField) > 200 || len(c.ReportField) > 200 || len(c.FreshnessField) > 200 || c.MinItems < 0 || c.MinItems > 100000 || c.MaxAgeSeconds < 0 || c.MaxAgeSeconds > 365*86400 {
		return invalidf("验收规则无效")
	}
	for _, field := range c.RequiredFields {
		if strings.TrimSpace(field) == "" || len(field) > 200 {
			return invalidf("验收字段无效")
		}
	}
	if (c.ItemsField == "") != (c.MinItems == 0) || (c.FreshnessField == "") != (c.MaxAgeSeconds == 0) {
		return invalidf("数量、时效验收需要同时指定字段和阈值")
	}
	if len(c.RequiredFields) == 0 && c.TrueField == "" && c.ItemsField == "" && c.FreshnessField == "" {
		return invalidf("至少需要一项独立业务验收条件")
	}
	return nil
}

func projectFile(root, relative string) (string, error) {
	if root == "" || !filepath.IsAbs(root) || relative == "" || filepath.IsAbs(relative) || filepath.VolumeName(relative) != "" {
		return "", invalidf("需要项目内相对文件路径")
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	p, err := filepath.EvalSymlinks(filepath.Join(base, relative))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", invalidf("文件不在项目目录内")
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return "", invalidf("需要项目内普通文件")
	}
	return p, nil
}

func readLimitedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("文件超出大小限制")
	}
	return data, nil
}

func validateReportURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") || len(raw) > 2048 {
		return nil, invalidf("只支持明确的 HTTPS 信息源地址；不允许嵌入凭证")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !publicReportIP(ip) {
		return nil, invalidf("仅支持公开 HTTPS 信息源")
	}
	return u, nil
}

func publicReportIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
		return false
	}
	for _, p := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32", "2001::/32", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16"} {
		if netip.MustParsePrefix(p).Contains(ip) {
			return false
		}
	}
	return true
}

// A fixed, approved public HTTPS endpoint is read once. Redirects, proxies,
// credentials and connections to non-public addresses are not permitted.
func reportHTTPClient() *http.Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, errors.New("没有可用的地址")
			}
			for _, ip := range ips {
				if !publicReportIP(ip) {
					return nil, errors.New("信息源地址不在公开网络范围内")
				}
			}
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
		},
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
		DisableKeepAlives: true,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (c Core) ProposeScheduleRecipe(ctx context.Context, actor Actor, in ScheduleRecipeInput) (*ScheduleRecipe, error) {
	if err := requireAgent(actor); err != nil {
		return nil, err
	}
	if c.scheduler == nil {
		return nil, ErrInvalidInput
	}
	if err := checkLine("名称", in.Name, 1, 100); err != nil {
		return nil, err
	}
	if err := validateContract(in.Contract); err != nil {
		return nil, err
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = 30
	}
	if in.MaxAttempts == 0 {
		in.MaxAttempts = 1
	}
	if in.TimeoutSeconds < 1 || in.TimeoutSeconds > 300 || in.MaxAttempts < 1 || in.MaxAttempts > 3 {
		return nil, invalidf("超时 1–300 秒，尝试次数 1–3")
	}
	board, err := c.GetBoard(ctx, in.BoardID)
	if err != nil {
		return nil, err
	}
	if in.CandidateSource != "" && (in.Kind != ScheduleModeScript || in.RepairRunID <= 0) {
		return nil, invalidf("只有关联脚本修复可提交候选内容")
	}
	candidate := in.CandidateSource
	in.CandidateSource = ""
	row := ScheduleRecipe{ScheduleRecipeInput: in, ProjectPath: board.ProjectPath, CreatedBy: actor.Name, CreatedAt: time.Now()}
	if board.ProjectPath != "" {
		if resolved, e := filepath.EvalSymlinks(board.ProjectPath); e == nil {
			row.ResolvedRoot = resolved
		}
	}
	switch in.Kind {
	case ScheduleModeScript:
		if in.Function != "" || in.Source != "" {
			return nil, invalidf("脚本类型不能指定函数或信息源")
		}
		path := in.ScriptPath
		if candidate == "" {
			var err error
			path, err = projectFile(board.ProjectPath, in.ScriptPath)
			if err != nil {
				return nil, err
			}
		}
		if filepath.IsAbs(in.ScriptPath) || in.ScriptPath == "" {
			return nil, invalidf("需要项目内相对脚本路径")
		}
		switch filepath.Ext(path) {
		case ".py", ".js", ".sh":
		default:
			return nil, invalidf("仅支持 .py、.js、.sh")
		}
		var data []byte
		if candidate != "" {
			data = []byte(candidate)
			if len(data) > scheduleScriptLimit {
				return nil, invalidf("候选脚本超限")
			}
		} else {
			data, err = readLimitedFile(path, scheduleScriptLimit)
			if err != nil {
				return nil, err
			}
		}
		if len(data) == 0 || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return nil, invalidf("脚本内容无效")
		}
		sum := sha256.Sum256(data)
		row.ScriptDigest = hex.EncodeToString(sum[:])
		row.ScriptSnapshot = data
	case ScheduleModeFunction, ScheduleModeAgent:
		if in.ScriptPath != "" {
			return nil, invalidf("函数类型不能指定脚本")
		}
		switch in.Function {
		case "json_file":
			if _, err := projectFile(board.ProjectPath, in.Source); err != nil {
				return nil, err
			}
		case "https_json":
			if _, err := validateReportURL(in.Source); err != nil {
				return nil, err
			}
		default:
			return nil, invalidf("未知业务函数")
		}
	default:
		return nil, invalidf("未知执行类型")
	}
	s := c.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.RepairRunID != 0 {
		var run ScheduleRun
		if err := s.db.WithContext(ctx).First(&run, in.RepairRunID).Error; err != nil {
			return nil, err
		}
		if run.BoardID != in.BoardID || run.RepairCardID == 0 || run.Status != "repairing" {
			return nil, invalidf("修复任务与运行不匹配")
		}
		card, err := c.GetCard(ctx, run.RepairCardID)
		if err != nil {
			return nil, err
		}
		if card.ClaimedBy != actor.Name || card.ClaimExpiresAt == nil || !card.ClaimExpiresAt.After(time.Now()) {
			return nil, invalidf("需要领取关联修复任务")
		}
		var original ScheduleRecipe
		if err := s.db.First(&original, run.RecipeID).Error; err != nil {
			return nil, err
		}
		if !sameRepairScope(original, row) {
			return nil, invalidf("候选修复不能更改原验收规则或执行范围")
		}
	}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return nil, err
	}
	row.ScriptSnapshot = nil
	return &row, nil
}

func sameRepairScope(a, b ScheduleRecipe) bool {
	x, _ := json.Marshal(a.Contract)
	y, _ := json.Marshal(b.Contract)
	return a.BoardID == b.BoardID && a.Kind == b.Kind && a.ProjectPath == b.ProjectPath && a.ResolvedRoot == b.ResolvedRoot && a.ScriptPath == b.ScriptPath && a.Function == b.Function && a.Source == b.Source && a.AllowRepair == b.AllowRepair && a.MaxAttempts == b.MaxAttempts && a.TimeoutSeconds == b.TimeoutSeconds && bytes.Equal(x, y)
}

func (c Core) ListScheduleRecipes(ctx context.Context, actor Actor, boardID int64) ([]ScheduleRecipe, error) {
	if err := actor.Validate(); err != nil {
		return nil, err
	}
	rows := []ScheduleRecipe{}
	if c.scheduler == nil {
		return rows, nil
	}
	if actor.IsAgent() && boardID <= 0 {
		return nil, invalidf("需要项目编号")
	}
	q := c.scheduler.db.WithContext(ctx).Omit("script_snapshot").Order("id DESC")
	if boardID > 0 {
		q = q.Where("board_id = ?", boardID)
	}
	err := q.Limit(500).Find(&rows).Error
	return rows, err
}

func (c Core) GetScheduleRecipe(ctx context.Context, actor Actor, id int64) (*RecipeDetail, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	if c.scheduler == nil {
		return nil, ErrInvalidInput
	}
	var r ScheduleRecipe
	if id <= 0 {
		return nil, ErrScheduleNotFound
	}
	if err := c.scheduler.db.WithContext(ctx).First(&r, id).Error; err != nil {
		return nil, err
	}
	return &RecipeDetail{ScheduleRecipe: r, Script: string(r.ScriptSnapshot)}, nil
}

func (c Core) ApproveScheduleRecipe(ctx context.Context, actor Actor, id int64) (*ScheduleRecipe, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	if c.scheduler == nil || id <= 0 {
		return nil, ErrInvalidInput
	}
	s := c.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	var r ScheduleRecipe
	if err := s.db.WithContext(ctx).First(&r, id).Error; err != nil {
		return nil, err
	}
	board, err := c.GetBoard(ctx, r.BoardID)
	if err != nil || board.ProjectPath != r.ProjectPath {
		return nil, invalidf("项目路径已变化，需要重新提议")
	}
	if r.ApprovedAt == nil {
		now := time.Now()
		r.ApprovedAt = &now
		r.ApprovedBy = actor.Name
		if err := s.db.WithContext(ctx).Model(&ScheduleRecipe{}).Where("id = ?", id).Updates(map[string]any{"approved_at": now, "approved_by": actor.Name}).Error; err != nil {
			return nil, err
		}
	}
	r.ScriptSnapshot = nil
	return &r, nil
}

func (s *scheduler) approvedRecipe(ctx context.Context, in ScheduleInput) (ScheduleRecipe, error) {
	var r ScheduleRecipe
	if in.RecipeID <= 0 {
		return r, invalidf("需要已审核的执行定义")
	}
	if err := s.db.WithContext(ctx).First(&r, in.RecipeID).Error; err != nil {
		return r, err
	}
	if r.BoardID != in.BoardID || r.Kind != in.Mode {
		return r, invalidf("执行定义与项目或执行类型不匹配")
	}

	if in.Enabled && r.ApprovedAt == nil {
		return r, invalidf("执行定义尚未获得用户授权")
	}
	return r, nil
}

// ScheduleExecution is the executor's report. Validation is performed
// separately from the process's self-reported success.
type scheduleExecution struct {
	Data        map[string]any
	Report      string
	SelfSuccess *bool
}
type scheduleOutcome struct {
	execution  string
	validation string
	delivery   string
	report     string
	evidence   []string
	problem    string
	transient  bool
}

func failOutcome(stage, problem string, retry bool) scheduleOutcome {
	return scheduleOutcome{execution: stage, validation: "pending", delivery: "pending", problem: problem, transient: retry}
}
func parseObject(raw []byte) (map[string]any, error) {
	var data map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil || data == nil {
		return nil, errors.New("输出不是 JSON 对象")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("JSON 后存在额外内容")
	}
	return data, nil
}
func fieldValue(data any, path string) (any, bool) {
	for _, key := range strings.Split(path, ".") {
		obj, ok := data.(map[string]any)
		if !ok {
			return nil, false
		}
		data, ok = obj[key]
		if !ok {
			return nil, false
		}
	}
	return data, data != nil
}
func meaningful(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return v != nil
}
func verifyExecution(r ScheduleRecipe, x scheduleExecution, now time.Time) scheduleOutcome {
	out := scheduleOutcome{execution: "completed", validation: "passed", delivery: "stored", report: x.Report}
	check := func(ok bool, label string) {
		if ok {
			out.evidence = append(out.evidence, label)
		} else {
			out.validation = "failed"
			out.delivery = "pending"
			if out.problem == "" {
				out.problem = label
			}
		}
	}
	check(x.SelfSuccess != nil && *x.SelfSuccess, "executor.success == true")
	check(strings.TrimSpace(x.Report) != "" && len(x.Report) <= 64<<10, "报告存在且大小有效")
	for _, f := range r.Contract.RequiredFields {
		v, ok := fieldValue(x.Data, f)
		check(ok && meaningful(v), "字段存在且有效: "+f)
	}
	if f := r.Contract.TrueField; f != "" {
		v, _ := fieldValue(x.Data, f)
		b, ok := v.(bool)
		check(ok && b, "布尔检查: "+f)
	}
	if f := r.Contract.ItemsField; f != "" {
		v, _ := fieldValue(x.Data, f)
		a, ok := v.([]any)
		check(ok && len(a) >= r.Contract.MinItems, fmt.Sprintf("记录数检查: %s >= %d", f, r.Contract.MinItems))
	}
	if f := r.Contract.FreshnessField; f != "" {
		v, _ := fieldValue(x.Data, f)
		str, _ := v.(string)
		at, err := time.Parse(time.RFC3339, str)
		check(err == nil && !at.After(now.Add(time.Minute)) && now.Sub(at) <= time.Duration(r.Contract.MaxAgeSeconds)*time.Second, "数据时效检查: "+f)
	}
	// A failed check never publishes the unverified report as successful.
	if out.problem != "" {
		out.report = ""
	}
	return out
}

type limitedOutput struct {
	buf   bytes.Buffer
	limit int
}

func (w *limitedOutput) Write(p []byte) (int, error) {
	remaining := w.limit - w.buf.Len()
	if len(p) > remaining {
		if remaining > 0 {
			_, _ = w.buf.Write(p[:remaining])
		}
		return remaining, errors.New("输出超出限制")
	}
	return w.buf.Write(p)
}

func executeRecipe(ctx context.Context, r ScheduleRecipe, client *http.Client) scheduleOutcome {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.TimeoutSeconds)*time.Second)
	defer cancel()
	var raw []byte
	if r.ResolvedRoot != "" {
		resolved, err := filepath.EvalSymlinks(r.ProjectPath)
		if err != nil || resolved != r.ResolvedRoot {
			return failOutcome("failed", "项目目录已变化，需要重新审核", false)
		}
	}
	if r.Kind == ScheduleModeScript {
		path := r.ScriptPath
		sum := sha256.Sum256(r.ScriptSnapshot)
		if len(r.ScriptSnapshot) == 0 || hex.EncodeToString(sum[:]) != r.ScriptDigest {
			return failOutcome("failed", "已审核脚本快照校验失败", false)
		}
		interpreter := map[string]string{".py": "python3", ".js": "node", ".sh": "sh"}[filepath.Ext(path)]
		binary, err := exec.LookPath(interpreter)
		if err != nil {
			return failOutcome("failed", "未安装脚本运行环境: "+interpreter, false)
		}
		// Execute the exact reviewed bytes, not a mutable command string.
		temp, err := os.MkdirTemp("", "slate-schedule-")
		if err != nil {
			return failOutcome("failed", "无法创建临时执行目录", false)
		}
		defer os.RemoveAll(temp)
		staged := filepath.Join(temp, "script"+filepath.Ext(path))
		if err = os.WriteFile(staged, r.ScriptSnapshot, 0600); err != nil {
			return failOutcome("failed", "无法准备脚本", false)
		}
		cmd := exec.CommandContext(ctx, binary, staged)
		configureScheduleProcess(cmd)
		cmd.Dir = r.ProjectPath
		// Never pass the Slate process's credentials or arbitrary environment to a scheduled script.
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "TMPDIR=" + temp, "TEMP=" + temp, "TMP=" + temp}
		if os.PathSeparator == '\\' {
			cmd.Env = append(cmd.Env, "SystemRoot="+os.Getenv("SystemRoot"))
		}
		cmd.WaitDelay = 2 * time.Second
		stdout := &limitedOutput{limit: scheduleOutputLimit}
		stderr := &limitedOutput{limit: 16 << 10}
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err = cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return failOutcome("interrupted", "脚本被取消或超时，结果未确认", false)
			}
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return failOutcome("failed", fmt.Sprintf("脚本退出码: %d", exit.ExitCode()), false)
			}
			return failOutcome("failed", "脚本无法启动或输出超限", false)
		}
		raw = stdout.buf.Bytes()
		obj, err := parseObject(raw)
		if err != nil {
			return failOutcome("failed", err.Error(), false)
		}
		self, ok := obj["success"].(bool)
		if !ok {
			return failOutcome("failed", "缺少布尔 success 返回值", false)
		}
		dataObj, ok := obj["data"].(map[string]any)
		if !ok {
			return failOutcome("failed", "缺少 data 对象", false)
		}
		report, _ := obj["report"].(string)
		return verifyExecution(r, scheduleExecution{Data: dataObj, Report: report, SelfSuccess: &self}, time.Now())
	}
	switch r.Function {
	case "json_file":
		path, err := projectFile(r.ProjectPath, r.Source)
		if err != nil {
			return failOutcome("failed", "信息文件不存在或不在批准范围内", false)
		}
		raw, err = readLimitedFile(path, scheduleOutputLimit)
		if err != nil {
			return failOutcome("failed", "读取信息文件失败或超限", false)
		}
	case "https_json":
		if _, err := validateReportURL(r.Source); err != nil {
			return failOutcome("failed", "信息源地址无效", false)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.Source, nil)
		if err != nil {
			return failOutcome("failed", "请求配置无效", false)
		}
		req.Header.Set("Accept", "application/json")
		if client == nil {
			client = reportHTTPClient()
		}
		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return failOutcome("interrupted", "信息源读取超时或取消", errors.Is(ctx.Err(), context.DeadlineExceeded))
			}
			return failOutcome("failed", "信息源不可用", true)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return failOutcome("failed", fmt.Sprintf("信息源返回 HTTP %d", res.StatusCode), res.StatusCode == 429 || res.StatusCode >= 500)
		}
		raw, err = io.ReadAll(io.LimitReader(res.Body, scheduleOutputLimit+1))
		if err != nil {
			return failOutcome("failed", "信息源返回不完整", true)
		}
		if len(raw) > scheduleOutputLimit {
			return failOutcome("failed", "信息源响应超出大小限制", false)
		}
	default:
		return failOutcome("failed", "未知业务函数", false)
	}
	obj, err := parseObject(raw)
	if err != nil {
		return failOutcome("failed", err.Error(), false)
	}
	report := ""
	if r.Contract.ReportField != "" {
		value, _ := fieldValue(obj, r.Contract.ReportField)
		report, _ = value.(string)
	} else {
		selected := map[string]any{}
		for _, f := range append(append(append([]string{}, r.Contract.RequiredFields...), r.Contract.TrueField, r.Contract.ItemsField), r.Contract.FreshnessField) {
			if f != "" {
				if value, ok := fieldValue(obj, f); ok {
					selected[f] = value
				}
			}
		}
		data, _ := json.MarshalIndent(selected, "", "  ")
		report = string(data)
	}
	truth := true
	return verifyExecution(r, scheduleExecution{Data: obj, Report: report, SelfSuccess: &truth}, time.Now())
}

func (c Core) TestScheduleRecipe(ctx context.Context, actor Actor, id int64) (*ScheduleRecipe, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	if c.scheduler == nil || id <= 0 {
		return nil, ErrInvalidInput
	}
	s := c.scheduler
	var r ScheduleRecipe
	if err := s.db.WithContext(ctx).First(&r, id).Error; err != nil {
		return nil, err
	}
	if r.ApprovedAt == nil {
		return nil, invalidf("先审核执行定义再试跑")
	}
	board, err := c.GetBoard(ctx, r.BoardID)
	if err != nil {
		return nil, err
	}
	if board.ProjectPath != r.ProjectPath {
		return nil, invalidf("项目路径已变化")
	}
	outcome := executeRecipe(ctx, r, s.httpClient)
	passed := outcome.problem == ""
	now := time.Now()
	if err := s.db.WithContext(ctx).Model(&ScheduleRecipe{}).Where("id = ?", id).Updates(map[string]any{"test_passed": passed, "tested_at": now, "test_error": outcome.problem, "test_evidence": encodeEvidence(outcome.evidence)}).Error; err != nil {
		return nil, err
	}
	r.TestPassed = &passed
	r.TestedAt = &now
	r.TestError = outcome.problem
	r.TestEvidence = outcome.evidence
	r.ScriptSnapshot = nil
	return &r, nil
}
