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
				if strings.Contains(raw, "run_fixed_acceptance") {
					t.Fatal("unconfigured fixed runner exposed")
				}
				for _, name := range []string{"start_acceptance_batch", "finish_acceptance_batch", "get_acceptance_matrix", "start_test_run", "finish_test_run", "record_acceptance_evidence", "correct_acceptance_evidence", "classify_baseline_failure"} {
					if strings.Contains(raw, name) != scoped {
						t.Fatalf("%s scope=%t host did not fence %s: %s", host, scoped, name, raw)
					}
				}
			})
		}
	}
}

func TestObserveDispatchAcceptanceTargetDistinguishesUncommittedFiles(t *testing.T) {
	_, _, board, _ := setupMergeTest(t)
	dir := board.ProjectPath
	head, dirty, err := observeDispatchAcceptanceTarget(t.Context(), dir)
	if err != nil || dirty || len(head) != 40 {
		t.Fatalf("clean identity %q %t %v", head, dirty, err)
	}
	path := filepath.Join(dir, "uncommitted-test.txt")
	if err := os.WriteFile(path, []byte("uncommitted test source"), 0600); err != nil {
		t.Fatal(err)
	}
	got, dirty, err := observeDispatchAcceptanceTarget(t.Context(), dir)
	if err != nil || !dirty || got != head {
		t.Fatalf("dirty identity %q %t %v", got, dirty, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	got, dirty, err = observeDispatchAcceptanceTarget(t.Context(), dir)
	if err != nil || dirty || got != head {
		t.Fatalf("restored identity %q %t %v", got, dirty, err)
	}
}
