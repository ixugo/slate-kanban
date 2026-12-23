package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

const descriptionHashExtKey = "description_sha256"

// cardDescriptionHash 把任务描述文本编成固定长度的摘要，用来比对正文有没有改过。
func cardDescriptionHash(description string) string {
	sum := sha256.Sum256([]byte(description))
	return hex.EncodeToString(sum[:])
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
