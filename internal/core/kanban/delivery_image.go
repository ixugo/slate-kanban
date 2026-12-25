package kanban

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"slices"
	"strings"

	"github.com/ixugo/goddd/pkg/orm"
	_ "golang.org/x/image/webp"
)

const (
	// 与桌面端单次上传数量对齐，限制一次事务中的图片读取次数。
	maxRuntimeShots = 12
	// 解码前限制像素数，避免小文件在服务端展开时耗尽内存。
	maxShotPixels = 32 << 20
	// 交付标记与 Agent 提示词保持一致。
	previewHeader = "<!-- slate-delivery:preview -->"
	resultHeader  = "<!-- slate-delivery:result -->"
	runtimeLabel  = "运行截图"
)

var (
	designHost = regexp.MustCompile(`(?i)\b(?:figma\.(?:com|site|short\.gy)|fig\.ma)\b`)
	reviewLine = regexp.MustCompile(`(?m)^Slate review: (?:[0-9a-f]{6}|[0-9a-f]{40}|[0-9a-f]{64})\.\.(?:[0-9a-f]{6}|[0-9a-f]{40}|[0-9a-f]{64})\r?$`)
	shotLine   = regexp.MustCompile(`^!\[[^\]]*\]\(/api/v1/attachments/([0-9a-f]{32})\)$`)
)

// RequiresRuntimeScreenshots is the single hard-gate decision. Only an
// explicitly selected visual evidence type requires screenshots. Auto and
// nonvisual types may provide shots, but words, links or old proofs never
// escalate their requirements.
func RequiresRuntimeScreenshots(kind string) bool {
	switch kind {
	case "ui", "interaction", "mixed":
		return true
	default:
		return false
	}
}

// ValidateRuntimePreviewText validates typed screenshot syntax only. Explicit
// visual cards enforce design-input versus runtime screenshot in Core.
func ValidateRuntimePreviewText(text string) error {
	for line := range strings.Lines(text) {
		if strings.HasPrefix(strings.TrimSpace(line), "![") {
			return invalidf("预览截图必须通过结构化 screenshots 字段提供")
		}
	}
	return nil
}

// runtimeTokens 线性解析围栏外的预览段，文字、链接、引用或示例都不能充当截图。
func runtimeTokens(body string, required bool) ([]string, error) {
	var tokens []string
	preview, declared := false, false
	for _, line := range strings.Split(reworkText(body), "\n") {
		line = strings.TrimRight(line, " \t\r")
		if strings.HasPrefix(line, "<!-- slate-delivery:") || strings.HasPrefix(line, "#") {
			preview, declared = line == previewHeader, false
			continue
		}
		if !preview || line == "" {
			continue
		}
		if required && designHost.MatchString(line) {
			return nil, invalidf("Figma 是需求输入，请从交付预览移除并提供运行截图")
		}
		if line == runtimeLabel {
			declared = true
			continue
		}
		if declared && strings.HasPrefix(line, "![") {
			m := shotLine.FindStringSubmatch(line)
			if m == nil || len(tokens) >= maxRuntimeShots {
				return nil, invalidf("运行截图须每行一张 Slate 图片，最多 %d 张", maxRuntimeShots)
			}
			tokens = append(tokens, m[1])
		}
	}
	return tokens, nil
}

// checkFreshShot 只接受还未被任务或评论引用的新上传，正常入库仍交给 commitImages。
func (u *unit) checkFreshShot(ctx context.Context, token string) error {
	if u.core.uploads == nil || u.core.resources == nil {
		return ErrResourcesDisabled
	}
	if _, err := u.attachment.GetByToken(ctx, token); err == nil {
		return invalidf("截图已使用，请重新运行当前版本并上传新截图")
	} else if !orm.IsErrRecordNotFound(err) {
		return wrapDB("读取截图", err)
	}
	_, data, found, err := u.core.readUpload(token)
	if err != nil {
		return wrapDB("读取上传的截图", err)
	}
	if !found {
		return invalidf("未找到上传的运行截图")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxShotPixels/cfg.Height {
		return invalidf("运行截图损坏或尺寸过大")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return invalidf("运行截图无法解码")
	}
	return nil
}

// shotProof 只由服务端写入扩展，审批绑定研发评论和人工返工轮次，避免借用旧审批。
type shotProof struct {
	Iteration   int   `json:"iteration"`
	Development int64 `json:"development,omitempty"`
	Approved    bool  `json:"approved,omitempty"`
	Deferred    bool  `json:"deferred,omitempty"`
}

// latestShots 从后向前找到本轮最近的研发交接及其审批，普通评论不能伪造扩展。
func latestShots(card *Card, comments []*Comment) (development, approval int64) {
	var reviewed int64
	for _, c := range slices.Backward(comments) {
		var fields struct {
			Proof *shotProof `json:"runtime_shots"`
		}
		if c.Ext == "" || json.Unmarshal([]byte(c.Ext), &fields) != nil || fields.Proof == nil {
			continue
		}
		p := fields.Proof
		if p.Iteration != card.Iteration {
			break
		}
		if !p.Approved {
			development = c.ID
			break
		}
		if approval == 0 {
			approval, reviewed = c.ID, p.Development
		}
	}
	if development != reviewed {
		approval = 0
	}
	return development, approval
}

// CheckMergeScreenshots 让桌面调度和 MCP 合并在运行 Git 前核对同一条审批，包括恢复旧审批时。
func CheckMergeScreenshots(card *CardDetail, approval int64) error {
	if !RequiresRuntimeScreenshots(card.EvidenceType) {
		return nil
	}
	_, id := latestShots(card.Card, card.Comments)
	if id == 0 || id != approval {
		return invalidf("请先用本轮独立运行截图重新审批")
	}
	return nil
}

// withShotProof 保留已有的测试、返工和桌面调度信息，避免覆盖合并凭证。
func withShotProof(ext string, p shotProof) (string, error) {
	fields := map[string]json.RawMessage{}
	if ext != "" {
		if err := json.Unmarshal([]byte(ext), &fields); err != nil {
			return "", err
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	fields["runtime_shots"] = raw
	data, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return string(data), checkCommentExt(string(data))
}

// shotReport 区分交接、审批和合并回执，避免把回执当作新一轮截图。
type shotReport struct {
	body, ext         string
	approval, receipt bool
	deferredHandoff   bool
}

// needsTextEvidence 明确指定的非界面部分要有测试证据，旧卡自动判断保留原交接格式。
func needsTextEvidence(kind string) bool {
	switch kind {
	case "backend", "config", "docs", "cli", "mixed":
		return true
	}
	return false
}

// deferredRuntimeShots 只接受本轮研发交接显式标明、交由独立审查的缺图项。
func deferredRuntimeShots(scope *DeliveryScope) bool {
	if scope == nil || scope.Kind != "limited" || scope.checkCoverage() != nil {
		return false
	}
	for _, check := range scope.Unverified {
		item := strings.TrimSpace(check.Item)
		reason, ok := strings.CutPrefix(item, "运行截图：")
		if !ok {
			reason, ok = strings.CutPrefix(item, "运行截图:")
		}
		if ok && strings.TrimSpace(reason) != "" && strings.TrimSpace(check.Owner) == "独立审查" {
			return true
		}
	}
	return false
}

func hasDeliveryEvidence(body string) bool {
	_, section, _ := strings.Cut(body, "<!-- slate-delivery:evidence -->")
	evidence, _, _ := strings.Cut(section, "<!-- slate-delivery:")
	switch strings.TrimSpace(evidence) {
	case "", "不适用", "未提供", "N/A":
		return false
	}
	return true
}

// checkScreenshots 在写审批或交接前检查本轮附件，合并回执只认已经校验的审批。
func (u *unit) checkScreenshots(ctx context.Context, card *Card, comments []*Comment, report shotReport) (string, error) {
	body, ext := report.body, report.ext
	if !report.approval && !report.receipt && needsTextEvidence(card.EvidenceType) {
		if !hasDeliveryEvidence(body) {
			return "", invalidf("请在测试证据段填写 %s 的实际验证结果", card.EvidenceType)
		}
	}
	required := RequiresRuntimeScreenshots(card.EvidenceType)
	tokens, err := runtimeTokens(body, required)
	if err != nil {
		return "", err
	}
	if !required {
		// Optional screenshots still must be actual uploaded files; do not create
		// a mandatory visual proof or require new ones at approval/merge.
		for _, token := range tokens {
			if err := u.checkFreshShot(ctx, token); err != nil {
				return "", err
			}
		}
		return ext, nil
	}
	dev, approved := latestShots(card, comments)
	if report.receipt {
		if approved == 0 || strings.Contains(body, resultHeader) {
			return "", invalidf("请先用本轮独立运行截图审批，合并回执不得重发实际结果段")
		}
		return ext, nil
	}
	if report.approval && dev != 0 && strings.Contains(body, resultHeader) {
		return "", invalidf("审查请只追加本轮截图，不要重发研发实际结果段")
	}
	if len(tokens) == 0 {
		if report.deferredHandoff && !report.approval && !report.receipt && hasDeliveryEvidence(body) {
			// Bind approval to this handoff even though the runtime screenshot is deferred.
			return withShotProof(ext, shotProof{Iteration: card.Iteration, Deferred: true})
		}
		return "", invalidf("涉及 UI，请在 %s 下一行写“运行截图”，再逐行附上本轮新上传的实际运行截图。%s", previewHeader, ScreenshotQualityHintZH)
	}
	for _, token := range tokens {
		if err := u.checkFreshShot(ctx, token); err != nil {
			return "", err
		}
	}
	return withShotProof(ext, shotProof{Iteration: card.Iteration, Development: dev, Approved: report.approval})
}
