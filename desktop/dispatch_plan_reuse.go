package desktop

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"slate-kanban/internal/core/kanban"
)

const (
	// publishedDevelopmentPlan 标记桌面端发出的研发方案评论，便于再次派发时识别。
	publishedDevelopmentPlan = "<!-- slate-desktop:development-plan -->"
	// descriptionHashExtKey 是评论扩展里记录任务描述快照摘要的键。
	descriptionHashExtKey = "description_sha256"
)

// cardDescriptionHash 把任务描述文本编成固定长度的摘要，用来比对正文有没有改过。
func cardDescriptionHash(description string) string {
	sum := sha256.Sum256([]byte(description))
	return hex.EncodeToString(sum[:])
}

// developmentPlanExt 给新发布的研发方案评论带上标记和当时的描述摘要。
func developmentPlanExt(description string) string {
	return commentExt(publishedDevelopmentPlan, description)
}

// startedMarkerExt 给正式开工标记附上开工时的描述摘要，方便旧数据里没有方案标记时仍能核对。
func startedMarkerExt(marker, description string) string {
	return commentExt(marker, description)
}

// commentExt 把派发标记和描述摘要写进评论扩展 JSON。
func commentExt(marker, description string) string {
	h := cardDescriptionHash(description)
	if marker == "" {
		return fmt.Sprintf(`{%q:%q}`, descriptionHashExtKey, h)
	}
	return fmt.Sprintf(`{%q:%q,%q:%q}`, markerExtKey, marker, descriptionHashExtKey, h)
}

// descriptionHashFromExt 从评论扩展里取出描述摘要；没有或读不出就视为无法确认。
func descriptionHashFromExt(ext string) (string, bool) {
	if ext == "" {
		return "", false
	}
	var fields map[string]any
	if json.Unmarshal([]byte(ext), &fields) != nil {
		return "", false
	}
	raw, ok := fields[descriptionHashExtKey].(string)
	return raw, ok && raw != ""
}

// findReusableDevelopmentPlan 仅识别旧数据。带摘要的方案无需相邻的开工评论；
// 无标记正文只在可信开工标记紧随其后且描述匹配时识别。人工留言独立交给正式阶段。
func findReusableDevelopmentPlan(card *kanban.CardDetail, job dispatchJob) (string, bool) {
	if job.review {
		return "", false
	}
	ordered := slices.Clone(card.Comments)
	slices.SortFunc(ordered, func(a, b *kanban.Comment) int { return cmp.Compare(a.ID, b.ID) })
	want := cardDescriptionHash(card.Description)
	for i := len(ordered) - 1; i >= 0; i-- {
		c := ordered[i]
		if c.AuthorKind != string(kanban.ActorAgent) {
			continue
		}
		hash, ok := descriptionHashFromExt(c.Ext)
		switch commentMarker(c) {
		case publishedDevelopmentPlan:
			return c.Body, ok && hash == want && strings.TrimSpace(c.Body) != ""
		case job.startedMarker():
			if !ok {
				continue
			}
			if hash != want || i == 0 {
				return "", false
			}
			prev := ordered[i-1]
			if prev.AuthorKind == string(kanban.ActorAgent) && prev.Author == c.Author && prev.Ext == "" && strings.TrimSpace(prev.Body) != "" && !strings.HasPrefix(commentMarker(prev), "<!-- slate-desktop:") {
				return prev.Body, true
			}
		}
	}
	return "", false
}
