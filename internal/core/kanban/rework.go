package kanban

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// 只识别技能约定的独立行，普通清单和旧卡不受影响。
var (
	blockerLine = regexp.MustCompile(`(?m)^[ \t]*- \[ \] (R[1-9][0-9]*-[0-9]{2,})[ \t]+阻塞(?:[ \t]|$)`)
	replyLine   = regexp.MustCompile(`(?m)^[ \t]*- \[[xX]\] (R[1-9][0-9]*-[0-9]{2,})[ \t]+(.+)$`)
)

// checkRework 按评论时间收集上次有效交接后的阻塞项，只信服务写入的交接标记。
// 扫描耗时与卡片的评论总字节数成正比，旧回复按内容去重，避免换编号照抄。
func checkRework(comments []*Comment, summary, ext string) (string, error) {
	pending := make(map[string]bool)
	used := make(map[string]bool)
	for _, c := range comments {
		if c.AuthorKind != string(ActorAgent) {
			continue
		}
		if c.Ext == "" {
			continue
		}
		var meta struct {
			State string `json:"rework_state"`
		}
		if err := json.Unmarshal([]byte(c.Ext), &meta); err != nil {
			return "", err
		}
		if meta.State == "accepted" {
			clear(pending)
			for _, reply := range replyLine.FindAllStringSubmatch(reworkText(c.Body), -1) {
				used[strings.Join(strings.Fields(reply[2]), " ")] = true
			}
			continue
		}
		if meta.State != "blocked" {
			continue
		}
		for _, item := range blockerLine.FindAllStringSubmatch(reworkText(c.Body), -1) {
			pending[item[1]] = true
		}
	}
	if len(pending) == 0 {
		return ext, nil
	}
	for _, reply := range replyLine.FindAllStringSubmatch(reworkText(summary), -1) {
		evidence := strings.Join(strings.Fields(reply[2]), " ")
		if evidence != "" && evidence != "处理结果和新证据" && !used[evidence] {
			delete(pending, reply[1])
		}
	}
	if len(pending) > 0 {
		return "", invalidf("请逐项补充处理结果和新证据，使用 - [x] 编号 处理结果和新证据，缺少或重复：%s", strings.Join(slices.Sorted(maps.Keys(pending)), "、"))
	}
	return markRework(ext, "accepted")
}

// markRework 保留桌面调度标记，让后续交接能识别已经处理过的阻塞项。
func markRework(ext, state string) (string, error) {
	fields := map[string]json.RawMessage{}
	if ext != "" {
		if err := json.Unmarshal([]byte(ext), &fields); err != nil {
			return "", err
		}
	}
	value, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	fields["rework_state"] = value
	data, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return string(data), checkCommentExt(string(data))
}

// markReviewBlockers 只为持有者在审查列发布的阻塞项做标记，避免误读研发计划和普通示例。
func (u *unit) markReviewBlockers(ctx context.Context, card *Card, body, ext string) (string, error) {
	if !strings.Contains(body, "阻塞") || !blockerLine.MatchString(reworkText(body)) {
		return ext, nil
	}
	cols, err := u.column.ListByBoard(ctx, card.BoardID)
	if err != nil {
		return "", wrapDB("核对审查列", err)
	}
	if !deliveryReviewColumn(columnByID(cols, card.ColumnID), cols) {
		return ext, nil
	}
	return markRework(ext, "blocked")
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
