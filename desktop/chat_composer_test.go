package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatSkillsPreferAgentsAndLoadOnlySelected(t *testing.T) {
	root := t.TempDir()
	for _, row := range []struct{ source, folder, name, body string }{
		{"agents", "review", "review", "preferred"},
		{"claude", "different-folder", "Review", "duplicate"},
		{"codex", "review", "review", "duplicate"},
		{"codex", "planning", "planning", "other"},
	} {
		dir := filepath.Join(root, "."+row.source, "skills", row.folder)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + row.name + "\ndescription: Example\n---\n" + row.body
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	skills := localChatSkills(root)
	if len(skills) != 2 || skills[1].Name != "review" || skills[1].Source != "agents" {
		t.Fatalf("catalog = %+v", skills)
	}
	content, err := chatSkillContext([]string{"review", "REVIEW"}, root)
	if err != nil || strings.Count(content, "preferred") != 1 || strings.Contains(content, "duplicate") || strings.Contains(content, "other") {
		t.Fatalf("context = %q, err = %v", content, err)
	}
}

func TestChatTaskCreatesInSelectedBoardThroughMCP(t *testing.T) {
	core, _, board, flow := newDispatchTestBoard(t)
	request := chatTaskRequest{Turn: "current-turn", Title: "Navigation", Description: "Keep the sidebar visible.", Acceptance: []string{"Given a project, opening it shows its board."}, Risk: "high"}
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := createChatTask(t.Context(), core.CreateCard, board.ID, "codex/session", "another-turn", string(raw)); err == nil {
		t.Fatal("accepted a request from another turn")
	}
	created, err := createChatTask(t.Context(), core.CreateCard, board.ID, "codex/session", "current-turn", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	detail, err := core.GetCardDetail(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := core.BoardSnapshot(t.Context(), board.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.BoardID != board.ID || detail.ColumnID != snapshot.Columns[0].ID || detail.ColumnID == flow.dev ||
		!detail.HumanOnly || detail.Risk != "high" || !strings.Contains(detail.Description, "- [ ] Given a project") ||
		!strings.Contains(detail.Description, "Slate chat: codex/session") || len(snapshot.Cards) != 1 {
		t.Fatalf("unexpected persisted card: %+v", detail)
	}
}

func TestChatUsageUsesHostTelemetry(t *testing.T) {
	output := []byte("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":40,\"cached_input_tokens\":10,\"output_tokens\":8}}")
	if usage := chatReplyUsage("codex", output); usage == nil || usage.Used != 48 || usage.Limit != 0 {
		t.Fatalf("usage = %+v", usage)
	}
}
