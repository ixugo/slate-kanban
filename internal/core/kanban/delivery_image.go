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
	"time"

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
	visualWork = regexp.MustCompile(`(?i)\b(?:ui|ux|frontend|front-end|figma|dialog|modal|sidebar|toolbar|layout|button|screen|popup|dropdown|tooltip|stylesheet|navbar|widget|css|tsx|jsx|vue)\b|前端|页面|頁面|界面|介面|弹窗|彈窗|窗口|視窗|按钮|按鈕|组件|元件|布局|佈局|样式|樣式|交互|设计稿|设计图|侧边栏|抽屉|对话框|菜单|弹层|卡片样式|字体|字号|图标|间距|边距|圆角|配色|悬浮|工具栏|输入框|表单|导航栏|视觉还原`)
	reviewLine = regexp.MustCompile(`(?m)^Slate review: (?:[0-9a-f]{6}|[0-9a-f]{40}|[0-9a-f]{64})\.\.(?:[0-9a-f]{6}|[0-9a-f]{40}|[0-9a-f]{64})\r?$`)
	shotLine   = regexp.MustCompile(`^!\[[^\]]*\]\(/api/v1/attachments/([0-9a-f]{32})\)$`)
)

// visualCard 同时看原需求和标签，避免只按工程师类型漏掉全栈完成的界面任务。
func visualCard(card *Card, tags []string) bool {
	return designHost.MatchString(card.URL) || visualWork.MatchString(card.Title+"\n"+card.Description) || slices.ContainsFunc(tags, visualWork.MatchString)
}

// needsShots 在当前事务内读取标签，防止更新标签和交接读到不同版本。
func (u *unit) needsShots(ctx context.Context, card *Card) (bool, error) {
	if visualCard(card, nil) {
		return true, nil
	}
	if len(card.TagIDs) == 0 {
		return false, nil
	}
	tags, err := u.tag.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return false, wrapDB("读取标签库", err)
	}
	return visualCard(card, newBoardIndex(u.now(), time.Local, nil, tags, nil).tagNames(card)), nil
}

// runtimeTokens 线性解析围栏外的预览段，文字、链接、引用或示例都不能充当截图。
func runtimeTokens(body string) ([]string, error) {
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
		if designHost.MatchString(line) {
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
	dev, id := latestShots(card.Card, card.Comments)
	if (dev != 0 || id != 0 || visualCard(card.Card, card.Tags)) && (id == 0 || id != approval) {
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
}

// reportsVisualChange 只读取实际结果段，避免测试日志和无关风险说明触发界面校验。
func reportsVisualChange(body string) bool {
	_, result, ok := strings.Cut(reworkText(body), resultHeader)
	if !ok {
		return false
	}
	result, _, _ = strings.Cut(result, "<!-- slate-delivery:")
	return visualWork.MatchString(result)
}

// checkScreenshots 在写审批或交接前检查本轮附件，合并回执只认已经校验的审批。
func (u *unit) checkScreenshots(ctx context.Context, card *Card, comments []*Comment, report shotReport) (string, error) {
	body, ext := report.body, report.ext
	tokens, err := runtimeTokens(body)
	if err != nil {
		return "", err
	}
	required, err := u.needsShots(ctx, card)
	if err != nil {
		return "", err
	}
	dev, approved := latestShots(card, comments)
	if !required && dev == 0 && len(tokens) == 0 && !reportsVisualChange(body) && !strings.Contains(body, "\n"+runtimeLabel+"\n") {
		return ext, nil
	}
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
		return "", invalidf("涉及 UI，请在 %s 下一行写“运行截图”，再逐行附上本轮新上传的实际运行截图", previewHeader)
	}
	for _, token := range tokens {
		if err := u.checkFreshShot(ctx, token); err != nil {
			return "", err
		}
	}
	return withShotProof(ext, shotProof{Iteration: card.Iteration, Development: dev, Approved: report.approval})
}
