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

// desktopActorComment 判断评论是不是当前这位工程师代表的桌面端写的。
func desktopActorComment(comment *kanban.Comment, job dispatchJob) bool {
	return comment.AuthorKind == string(kanban.ActorAgent) && comment.Author == job.engineer.Name
}

// knownDispatchMarker 判断字符串是不是桌面端约定的 HTML 派发标记。
func knownDispatchMarker(marker string) bool {
	return strings.HasPrefix(strings.TrimSpace(marker), "<!-- slate-desktop:")
}

// findReusableDevelopmentPlan 在研发重新派发时，判断能不能直接沿用上次已发布的方案正文。
// 任一条件拿不准就返回 false，宁可重新规划。
func findReusableDevelopmentPlan(card *kanban.CardDetail, job dispatchJob) (string, bool) {
	if job.review {
		return "", false
	}
	ordered := append([]*kanban.Comment(nil), card.Comments...)
	slices.SortFunc(ordered, func(a, b *kanban.Comment) int { return cmp.Compare(a.ID, b.ID) })

	started := job.startedMarker()
	startedIdx := -1
	for i, comment := range ordered {
		if commentMarker(comment) == verificationFailed {
			startedIdx = -1
		}
		if commentMarker(comment) == started {
			startedIdx = i
		}
	}
	if startedIdx <= 0 {
		return "", false
	}
	planComment := ordered[startedIdx-1]
	startedComment := ordered[startedIdx]
	if humanCommentAfter(ordered, planComment.ID) {
		return "", false
	}
	summary, ok := planCommentBody(planComment, job)
	if !ok {
		return "", false
	}
	planHash, planHasHash := descriptionHashFromExt(planComment.Ext)
	startedHash, startedHasHash := descriptionHashFromExt(startedComment.Ext)
	want := cardDescriptionHash(card.Description)
	if !planHasHash && !startedHasHash {
		return "", false
	}
	if planHasHash && planHash != want {
		return "", false
	}
	if startedHasHash && startedHash != want {
		return "", false
	}
	return summary, true
}

// humanCommentAfter 判断某条评论之后有没有人工留言。
func humanCommentAfter(ordered []*kanban.Comment, afterID int64) bool {
	for _, comment := range ordered {
		if comment.ID > afterID && comment.AuthorKind == string(kanban.ActorHuman) {
			return true
		}
	}
	return false
}

// planCommentBody 从紧邻开工标记前的那条评论里取出方案正文。
func planCommentBody(comment *kanban.Comment, job dispatchJob) (string, bool) {
	marker := commentMarker(comment)
	if marker == publishedDevelopmentPlan {
		body := strings.TrimSpace(comment.Body)
		return body, body != ""
	}
	if knownDispatchMarker(marker) {
		return "", false
	}
	if !desktopActorComment(comment, job) {
		return "", false
	}
	body := strings.TrimSpace(comment.Body)
	return body, body != ""
}
