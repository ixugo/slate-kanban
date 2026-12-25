package desktop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

func TestDualAutomaticModePinsCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name, version, servers, evidence, desc, reason string
		requested                                      bool
	}{
		{"eligible", "0.180.0", `[{"name":"slate","enabled":true},{"name":"optional","enabled":false}]`, "auto", "backend", dualReady, true},
		{"mixed team", "0.180.0", `[]`, "auto", "backend", dualTeamUnavailable, false},
		{"unsupported", "0.179.0", `[]`, "auto", "backend", dualAppServerUnavailable, true},
		{"extra MCP", "0.180.0", `[{"name":"figma","enabled":true}]`, "auto", "backend", dualExternalMCP, true},
		{"unverified MCP", "0.180.0", "not JSON", "auto", "backend", dualToolsUnknown, true},
		{"null MCP", "0.180.0", "null", "auto", "backend", dualToolsUnknown, true},
		{"missing MCP enabled", "0.180.0", `[{"name":"figma"}]`, "auto", "backend", dualToolsUnknown, true},
		{"missing MCP name", "0.180.0", `[{"enabled":false}]`, "auto", "backend", dualToolsUnknown, true},
		{"auto visual explicit", "0.180.0", `[]`, "auto", "修复前端页面布局，提供实际运行截图", dualNativeEvidence, true},
		{"visual", "0.180.0", `[]`, "ui", "backend", dualNativeEvidence, true},
		{"explicit Figma", "0.180.0", `[]`, "auto", "use https://www.figma.com/", dualNativeEvidence, true},
		{"native desktop", "0.180.0", `[]`, "auto", "真实桌面 validation", dualNativeEvidence, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			script := "#!/bin/sh\ncase \"$1\" in --version) echo 'codex-cli " + tc.version + "';; app-server) echo '--listen stdio://';; mcp) printf '%s\\n' '" + tc.servers + "';; *) exit 1;; esac\n"
			if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			card := &kanban.CardDetail{CardView: &kanban.CardView{Card: &kanban.Card{ID: 1, BoardID: 2, Key: "AUTO-1", Title: tc.desc, EvidenceType: tc.evidence}}}
			run := dispatchRun{sessions: t.TempDir()}
			job := dispatchJob{id: 1, boardID: 2, project: t.TempDir(), profile: testDispatchProfile("codex"), dualRequested: tc.requested}
			dual, err := run.pinDualMode(t.Context(), job, card, true)
			if err != nil || dual != (tc.reason == dualReady) {
				t.Fatalf("dual=%v err=%v", dual, err)
			}
			path, err := dualModePath(run.sessions, job, card)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var pin dualModePin
			if err = json.Unmarshal(raw, &pin); err != nil || pin.Reason != tc.reason || pin.Dual != dual {
				t.Fatalf("pin=%+v err=%v", pin, err)
			}
			// Future recruitment cannot repin either direction.
			job.dualRequested = !job.dualRequested
			again, err := run.pinDualMode(t.Context(), job, card, true)
			if err != nil || again != dual {
				t.Fatalf("repinned existing card: %v %v", again, err)
			}
			// Started legacy histories from old versions have no pin.
			card.ID = 3
			card.Key = "AUTO-3"
			card.StartedAt = new(time.Now())
			old, err := run.pinDualMode(context.Background(), job, card, false)
			if err != nil || old {
				t.Fatalf("legacy converted: %v %v", old, err)
			}
		})
	}
}

func TestDualAutomaticActualCheckoutToolCompatibility(t *testing.T) {
	bin, project, checkout := t.TempDir(), t.TempDir(), t.TempDir()
	exe := filepath.Join(bin, "codex")
	// The project-root preflight sees no inherited MCP; the exact task
	// checkout resolves one. No app-server invocation is allowed.
	script := "#!/bin/sh\ncase \"$1\" in --version) echo 'codex-cli 0.180.0';; app-server) echo '--listen stdio://';; mcp|--disable) if [ \"$PWD\" = \"" + checkout + "\" ]; then echo '[{\"name\":\"figma\",\"enabled\":true}]'; else echo '[]'; fi;; *) exit 1;; esac\n"
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if reason := dualHostReason(t.Context(), project); reason != dualReady {
		t.Fatal(reason)
	}
	tool, err := mcpapi.NewResultTool(json.RawMessage(`{"type":"object"}`), func(context.Context, json.RawMessage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	session := dispatchSession{dir: t.TempDir(), dual: true, dualAutomatic: true, structuredReceipt: true, resultTool: tool, resultURL: "http://127.0.0.1:1/result"}
	_, err = localDualCodexHost(t.Context(), exe, checkout, "no model turn", testDispatchProfile("codex"), true, session, []string{"submit_result"})
	if err == nil || !strings.Contains(err.Error(), dualExternalMCP) || !strings.Contains(err.Error(), "no model turn opened") || tool.HasSubmission() {
		t.Fatalf("unsafe actual checkout: %v", err)
	}
	if _, err := dualCodexScopedArgs(t.Context(), exe, checkout, session.resultURL, []byte(`["submit_result"]`), session); err == nil || !strings.Contains(err.Error(), dualExternalMCP) {
		t.Fatalf("scoped configuration recheck silently disabled external tools: %v", err)
	}
}
