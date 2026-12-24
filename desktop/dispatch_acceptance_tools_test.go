package desktop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

// Actual CLI-shaped children capture host tool allowlists. Receipt correction
// has no acceptance scope and must not get any of these write capabilities.
func TestAcceptanceBatchToolsExposedToScopedNativeHosts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	for _, host := range []string{"codex", "claude", "pi"} {
		for _, scoped := range []bool{false, true} {
			t.Run(host+map[bool]string{true: "/formal", false: "/receipt-only"}[scoped], func(t *testing.T) {
				bin := t.TempDir()
				t.Setenv("HOME", bin)
				t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
				script := `#!/bin/sh
printf '%s\n' "$@" > "$HOME/argv"
previous=
for argument do
 if [ "$previous" = "--extension" ]; then cat "$argument" >> "$HOME/argv"; fi
 previous="$argument"
done
exit 1
`
				if err := os.WriteFile(filepath.Join(bin, host), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
				tool, err := mcpapi.NewResultTool(json.RawMessage(`{"type":"object","properties":{"outcome":{"type":"string"}},"required":["outcome"]}`), func(context.Context, json.RawMessage) error { return nil })
				if err != nil {
					t.Fatal(err)
				}
				if scoped {
					tool.ScopeAcceptance(nil, 1, kanban.Actor{}, kanban.AcceptanceFence{}, func(context.Context) error { return nil })
				}
				// The fixture deliberately exits; only the real host's scoped
				// arguments and generated Pi extension are under test.
				_, _ = localDispatchHost(t.Context(), testDispatchProfile(host), bin, "fixture", true, dispatchSession{resultURL: "http://127.0.0.1:1", resultTool: tool})
				b, err := os.ReadFile(filepath.Join(bin, "argv"))
				if err != nil {
					t.Fatal(err)
				}
				raw := string(b)
				for _, name := range []string{"start_acceptance_batch", "finish_acceptance_batch", "get_acceptance_matrix", "start_test_run", "finish_test_run", "record_acceptance_evidence"} {
					if strings.Contains(raw, name) != scoped {
						t.Fatalf("%s scope=%t host did not fence %s: %s", host, scoped, name, raw)
					}
				}
			})
		}
	}
}
