package desktop

import (
	"encoding/json"
	"fmt"
	"strings"

	"slate-kanban/internal/core/kanban"
)

const (
	completedDevelopment = "<!-- slate-desktop:development-confirmed -->"
	completedReview      = "<!-- slate-desktop:reviewed -->"
	// markerExtKey 是评论扩展字段里存放派发标记的键。
	markerExtKey = "desktop_marker"
)

// markerExt 把派发标记写成评论扩展字段的 JSON 文本。
// 标记只含可见 ASCII 字符，%q 的输出就是合法的 JSON 字符串。
func markerExt(marker string) string {
	return fmt.Sprintf(`{%q:%q}`, markerExtKey, marker)
}

// commentMarker 取出一条评论带的派发标记。新评论存在扩展字段里；
// 旧版本把标记写在正文最后一行，仍然要认。
func commentMarker(comment *kanban.Comment) string {
	if comment.Ext != "" {
		var ext map[string]any
		if json.Unmarshal([]byte(comment.Ext), &ext) == nil {
			if marker, ok := ext[markerExtKey].(string); ok {
				return marker
			}
		}
		return ""
	}
	if _, last, ok := strings.CutLast(comment.Body, "\n"); ok {
		return last
	}
	return comment.Body
}

func (j dispatchJob) stageName() string {
	if j.review {
		return "review"
	}
	return "development"
}

func (j dispatchJob) startedMarker() string {
	return "<!-- slate-desktop:" + j.stageName() + "-started -->"
}

func (j dispatchJob) deferredMarker() string {
	return "<!-- slate-desktop:" + j.stageName() + "-deferred -->"
}
