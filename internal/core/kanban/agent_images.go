package kanban

import (
	"html"
	"net/url"
	"regexp"
	"strings"
)

const imageSuffix = `\.(?:png|jpe?g|webp|gif|svg|bmp|avif|heic|tiff?)\b`

var (
	// 普通链接、图片、引用式链接及 HTML 的目标可能是相对路径，且包含空格。
	imageDestination = regexp.MustCompile(`(?im)(?:\]\(\s*<?|^\s*\[[^\]\n]+\]:\s*<?|(?:src|href)\s*=\s*['"]?)([^\n<>"')]*?` + imageSuffix + `)`)
	localScheme      = regexp.MustCompile(`(?i)\b(?:(?:file|sandbox):/+[^\s<>]|slate-upload:)`)
	localImage       = regexp.MustCompile(`(?im)(?:^|[\s\x60（：])(?:[a-z]:[\\/]|~?/|\.{1,2}/|\\\\)[^\s<>"']*?` + imageSuffix)
)

// CheckLocalImages 拦截不能从看板访问的本地图片。桌面调度在提交代码前也调用此检查。
func CheckLocalImages(text string) error {
	if !strings.ContainsAny(text, ".%&:") {
		return nil
	}
	text = html.UnescapeString(text)
	if decoded, err := url.PathUnescape(text); err == nil {
		text = decoded
	}
	invalid := func() error {
		return invalidf("不能引用本地文件。图片请直接粘贴，或用 upload_image 上传后以返回的 markdown 替换本地链接并重试")
	}
	if localScheme.MatchString(text) || localImage.MatchString(text) {
		return invalid()
	}
	for _, match := range imageDestination.FindAllStringSubmatch(text, -1) {
		target := strings.ToLower(strings.TrimSpace(match[1]))
		if strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://") {
			continue
		}
		return invalid()
	}
	return nil
}
