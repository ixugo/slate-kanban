package mcpapi_test

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"slate-kanban/skills"
)

// TestRaceScriptResource 验证从 MCP 真能拿到技能引用的核验脚本，避免只在源码目录可用。
func TestRaceScriptResource(t *testing.T) {
	const uri = "slate://scripts/slate-go-race.py"
	sess := newStack(t).agent(t, "codex")
	res, err := sess.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
	if err != nil || len(res.Contents) != 1 {
		t.Fatalf("无法读取脚本: %v", err)
	}
	got := res.Contents[0]
	if got.URI != uri || got.MIMEType != "text/x-python" || !strings.Contains(got.Text, "-race") {
		t.Fatal("脚本类型或内容不符合预期")
	}
	for _, name := range []string{skills.DevelopmentName, skills.ReviewName} {
		doc, ok := skills.Builtin(name)
		if !ok || !strings.Contains(doc.Body, uri) {
			t.Fatalf("%s 未引用脚本", name)
		}
	}
	if !strings.Contains(skills.SlateKanban(), uri) {
		t.Fatal("完整技能未引用核验脚本")
	}
}

// TestRegenerateResource 确认客户端可以读取原始工具，两种角色都能看到授权边界。
func TestRegenerateResource(t *testing.T) {
	sess := newStack(t).agent(t, "codex")
	res, err := sess.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: skills.RegenerateURI})
	if err != nil || len(res.Contents) != 1 || res.Contents[0].Text != skills.RegenerateScript() {
		t.Fatalf("无法获取重算脚本 %v", err)
	}
	for _, name := range []string{skills.DevelopmentName, skills.ReviewName} {
		doc, ok := skills.Builtin(name)
		if !ok || !strings.Contains(doc.Body, skills.RegenerateURI) || !strings.Contains(doc.Body, "临时目录不是沙箱") {
			t.Fatalf("请核对 %s", name)
		}
	}
}
