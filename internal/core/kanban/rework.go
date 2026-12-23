package kanban

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// 限制一次提交的条目数和单条长度，避免挤占评论正文和扩展字段。
const (
	maxReworkItems = 16
	maxReworkText  = 1000
)

// ReworkItem 将问题编号和内容分开，避免正文排版改变交接要求。
type ReworkItem struct {
	ID   string `json:"id" jsonschema:"本轮唯一编号，例如 R1-01"`
	Text string `json:"text" jsonschema:"单行问题或处理证据，最多1000字"`
}

// 仅独立清单行参与校验，普通文字中的编号不是任务要求。
var (
	reworkID       = regexp.MustCompile(`^R[1-9][0-9]{0,7}-[0-9]{2,8}$`)
	suspectBlocker = regexp.MustCompile(`(?m)^[ \t]*[-*+] \[ \][ \t]+(R[0-9][^ \t\r\n]*)[ \t]*阻塞([^\r\n]*)`)
	replyLine      = regexp.MustCompile(`(?m)^[ \t]*[-*+] \[[xX]\][ \t]+(R[1-9][0-9]*-[0-9]{2,})([ \t]+|[:：][ \t]*|[（(])([^\r\n]*)`)
)

// Strip only syntactically recognized leading comment citations, never an
// arbitrary parenthesized assertion. Delimiter choice is presentation, not
// fresh evidence.
var leadingReplyReference = regexp.MustCompile(`(?i)^(?:\([ \t]*(?:评论[ \t]*ID|comment[ \t]+ID)[ \t]+[0-9]+[ \t]*\)|（[ \t]*(?:评论[ \t]*ID|comment[ \t]+ID)[ \t]+[0-9]+[ \t]*）)`)

func canonicalReplyEvidence(text string) string {
	text = strings.TrimLeftFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r == ':' || r == '：'
	})
	for {
		match := leadingReplyReference.FindStringIndex(text)
		if match == nil {
			break
		}
		text = strings.TrimLeftFunc(text[match[1]:], func(r rune) bool {
			return unicode.IsSpace(r) || r == ':' || r == '：'
		})
	}
	text = strings.Join(strings.Fields(text), " ")
	if !strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
		return ""
	}
	return text
}

// localizedReplyText keeps an attached comment reference as part of the
// evidence, while treating ordinary whitespace and colons as delimiters.
func localizedReplyText(match []string) string {
	if match[2] == "（" || match[2] == "(" {
		return match[2] + match[3]
	}
	return match[3]
}

// reworkMeta 用问题编号和证据摘要保留交接依据，完整文字只在正文显示一次。
type reworkMeta struct {
	State string            `json:"rework_state"`
	Items map[string]string `json:"rework_items"`
}

// evidenceKey 按统一空白识别照抄的旧证据，避免在短扩展中重复保存长正文。
func evidenceKey(text string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(text), " ")))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// readRework 按评论顺序重建待办和旧证据。只有旧评论需要回读 Markdown，耗时与评论总字节数成正比。
func readRework(comments []*Comment) (map[string]bool, map[string]bool, error) {
	pending, used := map[string]bool{}, map[string]bool{}
	for _, c := range comments {
		if c.AuthorKind != string(ActorAgent) || c.Ext == "" {
			continue
		}
		var meta reworkMeta
		if err := json.Unmarshal([]byte(c.Ext), &meta); err != nil {
			return nil, nil, err
		}
		switch meta.State {
		case "accepted":
			clear(pending)
			for _, hash := range meta.Items {
				used[hash] = true
			}
			// Historical hashes used the exact old delimiters/citations. Retain
			// those hashes and reconstruct canonical evidence only for actual
			// accepted lines bound to the stored ID and evidence hash.
			for _, reply := range replyLine.FindAllStringSubmatch(reworkText(c.Body), -1) {
				raw := localizedReplyText(reply)
				canonical := canonicalReplyEvidence(raw)
				if meta.Items != nil {
					stored, ok := meta.Items[reply[1]]
					if !ok || (stored != evidenceKey(raw) && stored != evidenceKey(canonical)) {
						continue
					}
				}
				used[evidenceKey(raw)] = true
				if canonical != "" {
					used[evidenceKey(canonical)] = true
				}
			}
		case "blocked":
			if meta.Items == nil {
				for _, item := range suspectBlocker.FindAllStringSubmatch(reworkText(c.Body), -1) {
					if reworkID.MatchString(item[1]) {
						pending[item[1]] = true
					}
				}
			}
			for id := range meta.Items {
				pending[id] = true
			}
		}
	}
	return pending, used, nil
}

// PendingReworkIDs uses the exact same replay as the real handoff gate.
func PendingReworkIDs(comments []*Comment) ([]string, error) {
	pending, _, err := readRework(comments)
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(pending)), nil
}

// ValidateDevelopmentReworkReplies is a read-only preflight for a desktop
// host's ready result. FinishCard still repeats this validation atomically
// using the current comments; this preflight never writes a comment.
func ValidateDevelopmentReworkReplies(comments []*Comment, summary string, replies []ReworkItem) error {
	_, _, err := checkRework(comments, summary, "", replies)
	return err
}

// checkRework 对照已存的编号逐项验收，拒绝漏答、换号照抄和无关的结构化回应。
func checkRework(comments []*Comment, summary, ext string, replies []ReworkItem) (string, string, error) {
	pending, used, err := readRework(comments)
	if err != nil {
		return "", "", err
	}
	if len(pending) == 0 {
		if replies != nil {
			return "", "", invalidf("没有待回应的阻塞项")
		}
		return summary, ext, nil
	}
	matches := replyLine.FindAllStringSubmatch(reworkText(summary), -1)
	if replies != nil && len(matches) > 0 {
		return "", "", invalidf("请勿同时在正文和 replies 中填写回应")
	}
	if replies == nil {
		for _, m := range matches {
			replies = append(replies, ReworkItem{m[1], localizedReplyText(m)})
		}
	} else {
		summary, err = renderRework(summary, replies, "- [x] ", " ")
		if err != nil {
			return "", "", err
		}
	}
	items := map[string]string{}
	for _, r := range replies {
		evidence := canonicalReplyEvidence(r.Text)
		hash := evidenceKey(evidence)
		if !pending[r.ID] || evidence == "" || evidence == "处理结果和新证据" || used[hash] || used[evidenceKey(r.Text)] {
			return "", "", invalidf("请核对返工编号和新证据，回应无效或重复：%s", r.ID)
		}
		delete(pending, r.ID)
		items[r.ID] = hash
	}
	if len(pending) > 0 {
		return "", "", invalidf("请逐项补充处理结果和新证据，缺少：%s", strings.Join(slices.Sorted(maps.Keys(pending)), "、"))
	}
	marked, err := markRework(ext, "accepted", items)
	return summary, marked, err
}

// markRework 保留桌面标记、测试检查点等其他扩展，避免覆盖既有审批信息。
func markRework(ext, state string, items map[string]string) (string, error) {
	fields := map[string]json.RawMessage{}
	if ext != "" {
		if err := json.Unmarshal([]byte(ext), &fields); err != nil {
			return "", err
		}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	fields["rework_state"] = json.RawMessage(`"` + state + `"`)
	fields["rework_items"] = raw
	data, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return string(data), checkCommentExt(string(data))
}

// renderRework 校验结构化输入并生成兼容旧客户端的可见清单，保留交付证据所在段落。
func renderRework(body string, items []ReworkItem, prefix, sep string) (string, error) {
	if len(items) == 0 || len(items) > maxReworkItems {
		return "", invalidf("请提供 1 到 %d 条返工项", maxReworkItems)
	}
	var lines strings.Builder
	for _, r := range items {
		if strings.TrimSpace(r.Text) == "" {
			return "", invalidf("返工内容不能为空")
		}
		if !reworkID.MatchString(r.ID) {
			return "", invalidf("返工编号应为 R1-01 这样的格式")
		}
		if err := checkLine("返工内容", r.Text, 1, maxReworkText); err != nil {
			return "", err
		}
		lines.WriteString(prefix + r.ID + sep + strings.TrimSpace(r.Text) + "\n")
	}
	const marker = "<!-- slate-delivery:evidence -->"
	if before, after, ok := strings.Cut(body, marker); ok && prefix == "- [x] " {
		body = before + marker + "\n" + lines.String() + after
	} else {
		body = strings.TrimSpace(body + "\n\n" + lines.String())
	}
	return body, checkText("评论内容", body, 1, maxCommentLen)
}

// ValidateReviewBlockerItems validates only the structured receipt. The
// authoritative transaction still verifies the current reviewer and card.
func ValidateReviewBlockerItems(items []ReworkItem) error {
	if len(items) == 0 || len(items) > maxReworkItems {
		return invalidf("请提供 1 到 %d 条返工项", maxReworkItems)
	}
	seen := map[string]bool{}
	for _, item := range items {
		if !reworkID.MatchString(item.ID) {
			return invalidf("返工编号应为 R1-01 这样的格式")
		}
		if seen[item.ID] {
			return invalidf("阻塞编号重复：%s", item.ID)
		}
		seen[item.ID] = true
		if err := checkLine("返工内容", item.Text, 1, maxReworkText); err != nil {
			return err
		}
		if canonicalReplyEvidence(item.Text) == "" {
			return invalidf("返工内容不能为空或仅引用评论")
		}
	}
	return nil
}

// parseReviewBlockers is shared between the desktop receipt preflight and
// the authoritative transaction. This is format validation only.
func parseReviewBlockers(body string) ([]ReworkItem, error) {
	var blockers []ReworkItem
	seen := map[string]bool{}
	for _, m := range suspectBlocker.FindAllStringSubmatch(reworkText(body), -1) {
		text := strings.TrimLeft(m[2], " \t。:：，,.；;、")
		// Parenthetical citations or descriptions immediately following the
		// label are legitimate delimiters. Keep the punctuation in the evidence.
		attachedParen := (strings.HasPrefix(text, "（") && strings.Contains(text, "）")) || (strings.HasPrefix(text, "(") && strings.Contains(text, ")"))
		if !reworkID.MatchString(m[1]) || (text == m[2] && !attachedParen) || canonicalReplyEvidence(text) == "" {
			return nil, invalidf("阻塞项格式错误，请使用 - [ ] R1-01 阻塞 问题描述")
		}
		if seen[m[1]] {
			return nil, invalidf("阻塞编号重复：%s", m[1])
		}
		seen[m[1]] = true
		blockers = append(blockers, ReworkItem{m[1], text})
	}
	return blockers, nil
}

// ValidateFailedReviewReceipt checks only determinate syntax and evidence
// fields. Storage, permissions and transitions are still checked atomically.
func ValidateFailedReviewReceipt(summary string, correction bool) error {
	return ValidateFailedReviewReceiptWithBlockers(summary, correction, nil)
}

// ValidateFailedReviewReceiptWithBlockers accepts legacy prose OR the
// structured blockers field. It never changes card state or trusts evidence
// to be true; the same rules are repeated by the transaction.
func ValidateFailedReviewReceiptWithBlockers(summary string, correction bool, typed []ReworkItem) error {
	if err := checkText("审查退回", strings.TrimSpace(summary), 1, maxCommentLen); err != nil {
		return err
	}
	if reviewLine.MatchString(reworkText(summary)) {
		return invalidf("审查退回不能附通过凭证")
	}
	blockers, err := parseReviewBlockers(summary)
	if err != nil {
		return err
	}
	if typed != nil {
		if len(blockers) > 0 {
			return invalidf("请勿同时在正文和 blockers 中列出阻塞项")
		}
		if err := ValidateReviewBlockerItems(typed); err != nil {
			return err
		}
		blockers = typed
		if _, err := renderRework(summary, typed, "- [ ] ", " 阻塞 "); err != nil {
			return err
		}
	}
	if correction && len(blockers) == 0 {
		return invalidf("补正须附本轮审核阻塞项和独立证据")
	}
	return ValidateTestReceiptLines(summary)
}

// markReviewBlockers 只给有效审查持有者发布的问题打标。旧格式接受中英文标点，疑似错误时列出编号。
func (u *unit) markReviewBlockers(ctx context.Context, card *Card, body, ext string, blockers []ReworkItem) (string, string, error) {
	matches := suspectBlocker.FindAllStringSubmatch(reworkText(body), -1)
	if blockers == nil && len(matches) == 0 {
		return body, ext, nil
	}
	cols, err := u.column.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return "", "", wrapDB("核对审查列", err)
	}
	if !deliveryReviewColumn(columnByID(cols, card.ColumnID), cols) {
		if blockers != nil {
			return "", "", invalidf("只有审查列可提交结构化阻塞项")
		}
		return body, ext, nil
	}
	if blockers != nil && len(matches) > 0 {
		return "", "", invalidf("请勿同时在正文和 blockers 中列出阻塞项")
	}
	if blockers == nil {
		blockers, err = parseReviewBlockers(body)
		if err != nil {
			return "", "", err
		}
	} else {
		if err := ValidateReviewBlockerItems(blockers); err != nil {
			return "", "", err
		}
		body, err = renderRework(body, blockers, "- [ ] ", " 阻塞 ")
		if err != nil {
			return "", "", err
		}
	}
	items := map[string]string{}
	for _, r := range blockers {
		if _, ok := items[r.ID]; ok {
			return "", "", invalidf("阻塞编号重复：%s", r.ID)
		}
		items[r.ID] = ""
	}
	marked, err := markRework(ext, "blocked", items)
	return body, marked, err
}

// reworkText 线性跳过 Markdown 围栏内的示例，防止把示例当作正式问题或回复。
func reworkText(body string) string {
	var text strings.Builder
	lines := strings.Split(body, "\n")
	for _, i := range plainCommentLines(lines) {
		line := lines[i]
		text.WriteString(line)
		text.WriteByte('\n')
	}
	return text.String()
}

// plainCommentLines 线性筛出围栏外行号，让返工校验和长测记录使用同一示例排除规则。
func plainCommentLines(lines []string) []int {
	var result []int
	var fence string
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
			continue
		}

		result = append(result, i)
	}
	return result
}
