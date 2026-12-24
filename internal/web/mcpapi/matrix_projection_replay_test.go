package mcpapi

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

// Optional deterministic replay of private experiment-only MCP event logs. No
// fixtures containing user/task data are bundled or ever sent to a provider.
func TestCompactRoleMatrixObservedReplay(t *testing.T) {
	dir := os.Getenv("SLATE_MATRIX_REPLAY_DIR")
	if dir == "" {
		t.Skip("no authorized isolated event fixtures")
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var before, after, count int
	for _, p := range files {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		role := strings.HasPrefix(filepath.Base(p), "review-")
		scope := &acceptanceScope{compactMatrix: true, reviewMatrix: role}
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 65536), 2*1024*1024)
		var n, old, newBytes int
		for s.Scan() {
			var e struct {
				Type string `json:"type"`
				Item struct {
					Tool      string          `json:"tool"`
					Arguments scopedMatrixIn  `json:"arguments"`
					Result    json.RawMessage `json:"result"`
				} `json:"item"`
			}
			if err := json.Unmarshal(s.Bytes(), &e); err != nil {
				continue
			}
			if e.Type != "item.completed" || e.Item.Tool != "get_acceptance_matrix" {
				continue
			}
			var prev struct {
				StructuredContent kanban.AcceptanceMatrix `json:"structured_content"`
			}
			if err := json.Unmarshal(e.Item.Result, &prev); err != nil {
				t.Fatal(err)
			}
			got, err := scope.projectMatrix(prev.StructuredContent, e.Item.Arguments)
			if err != nil {
				t.Fatal(err)
			}
			payload, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(payload)}}})
			if err != nil {
				t.Fatal(err)
			}
			old += len(e.Item.Result)
			newBytes += len(wire)
			n++
		}
		if err := s.Err(); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if n > 0 {
			t.Logf("%s reads=%d old=%d projected=%d", filepath.Base(p), n, old, newBytes)
		}
		count += n
		before += old
		after += newBytes
	}
	if count == 0 || after >= before {
		t.Fatalf("invalid replay count=%d old=%d new=%d", count, before, after)
	}
	t.Logf("Observed replay %d reads: original envelope %d bytes => candidate protocol response %d bytes", count, before, after)
}
