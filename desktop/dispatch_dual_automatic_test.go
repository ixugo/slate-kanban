package desktop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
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
