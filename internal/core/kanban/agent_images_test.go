package kanban_test

import (
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestLocalImageReferences(t *testing.T) {
	for _, invalid := range []string{
		"[未贴](file:///tmp/im-pc/return74/small-sample0.png)",
		"![图](<FILE:///Users/test/截图 1.PNG>)",
		"![图](/tmp/a.jpg)", "[图](./test.webp)", "[图](C:\\temp\\a.gif)",
		"截图：/private/tmp/a.jpeg", "sandbox:/mnt/data/a.png", "![x][ref]\n[ref]: ../a.png",
		"[web](https://example.org/ok.png) [local](file%3A%2F%2F%2Ftmp%2Fa.png)",
		"<img src='/tmp/test.png'>", "![x](slate-upload:../a.png)",
	} {
		if kanban.CheckLocalImages(invalid) == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	for _, valid := range []string{
		"![截图](/api/v1/attachments/0123456789abcdef0123456789abcdef)",
		"[预览](https://example.org/a.png)", "访问 http://localhost:7070/demo", "修改 /tmp/project/app.go，执行 ./test.sh",
	} {
		if err := kanban.CheckLocalImages(valid); err != nil {
			t.Errorf("rejected %q: %v", valid, err)
		}
	}
}
