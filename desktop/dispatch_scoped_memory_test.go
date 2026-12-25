package desktop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"slate-kanban/internal/web/mcpapi"
)

func TestScopedCodexMemoryFlagsOnlyForFormalHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	host := filepath.Join(dir, "codex")
	script := `#!/bin/sh
if [ "$1" = features ] && [ "$2" = list ]; then
 printf 'memories stable true\nexternal_agent_memory_import stable true\n'
 exit 0
fi
printf '%s\n' "$@" > "$HOME/actual-args"
exit 1
`
	if e := os.WriteFile(host, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if got := codexScopedMemoryFlags(t.Context(), host, dir); !slices.Equal(got, []string{"--disable", "memories", "--disable", "external_agent_memory_import"}) {
		t.Fatal(got)
	}
	tool, e := mcpapi.NewResultTool(json.RawMessage(`{"type":"object"}`), func(context.Context, json.RawMessage) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	_, _ = localDispatchHost(t.Context(), testDispatchProfile("codex"), dir, "fixture", false, dispatchSession{structuredReceipt: true, resultTool: tool, resultURL: "http://127.0.0.1:1"})
	args, e := os.ReadFile(filepath.Join(dir, "actual-args"))
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(args), "--disable\nmemories\n--disable\nexternal_agent_memory_import") {
		t.Fatalf("formal process flags: %s", args)
	}
	_, _ = localDispatchHost(t.Context(), testDispatchProfile("codex"), dir, "fixture", false, dispatchSession{})
	args, e = os.ReadFile(filepath.Join(dir, "actual-args"))
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(args), "--disable\nmemories") {
		t.Fatal("chat/non-scoped host memory altered")
	}
	if e = os.WriteFile(host, []byte("#!/bin/sh\nexit 1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	if got := codexScopedMemoryFlags(t.Context(), host, dir); len(got) != 0 {
		t.Fatalf("unsupported feature must fall back: %v", got)
	}
}
