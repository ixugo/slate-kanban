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
	// Only real, paired inline code delimiters in the supplied Markdown
	// can exempt literal path text. Decode afterwards so encoded backticks
	// and escaped openers cannot manufacture a code span.
	bareText := decodeImageText(maskInlineCode(text))
	text = decodeImageText(text)
	invalid := func() error {
		return invalidf("不能引用本地文件。图片请直接粘贴，或用 upload_image 上传后以返回的 markdown 替换本地链接并重试")
	}
	if localScheme.MatchString(text) || localImage.MatchString(bareText) {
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

// decodeImageText preserves the original URI/HTML/Markdown destination checks.
func decodeImageText(text string) string {
	text = html.UnescapeString(text)
	if decoded, err := url.PathUnescape(text); err == nil {
		return decoded
	}
	return text
}

// maskInlineCode masks only same-line, paired backtick runs of equal length
// with an unescaped opener. We deliberately do not exempt links, image
// destinations or local URI schemes inside code from their separate checks.
// Unmatched delimiters and encoded or backslash-escaped openers stay visible.
func maskInlineCode(text string) string {
	masked := []byte(text)
	for start := 0; start < len(text); {
		end := start
		for end < len(text) && text[end] != '\n' && text[end] != '\r' {
			end++
		}
		for i := start; i < end; {
			if text[i] != '`' {
				i++
				continue
			}
			open := i
			for i < end && text[i] == '`' {
				i++
			}
			width := i - open
			escapes := 0
			for j := open - 1; j >= start && text[j] == '\\'; j-- {
				escapes++
			}
			if escapes%2 != 0 {
				continue
			}
			for j := i; j < end; {
				if text[j] != '`' {
					j++
					continue
				}
				close := j
				for j < end && text[j] == '`' {
					j++
				}
				if j-close == width {
					for k := open; k < j; k++ {
						masked[k] = ' '
					}
					i = j
					break
				}
			}
		}
		start = end + 1
	}
	return string(masked)
}
