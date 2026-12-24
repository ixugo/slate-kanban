package desktop

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuietCheckReturnsActualExitAndRetainsFullLog(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("POSIX shell unavailable")
	}
	for _, tc := range []struct {
		name, script string
		code         int
	}{
		{"success", `printf "private output"; exit 0`, 0},
		{"small failure", `printf "diagnostic" >&2; exit 7`, 7},
		{"large failure", `printf "first"; i=0; while [ "$i" -lt 20000 ]; do printf "x"; i=$((i+1)); done; printf "last"; exit 13`, 13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", quietCheckShell, "slate-check", "sh", "-c", tc.script)
			cmd.Dir = t.TempDir()
			raw, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if tc.code == 0 && err != nil || tc.code != 0 && (!errors.As(err, &exitErr) || exitErr.ExitCode() != tc.code) {
				t.Fatalf("wrong exit %v output=%s", err, raw)
			}
			first, rest, _ := strings.Cut(string(raw), "\n")
			_, path, ok := strings.Cut(first, "full log: ")
			if !ok || !filepath.IsAbs(path) {
				t.Fatalf("missing external log path: %q", first)
			}
			t.Cleanup(func() { _ = os.Remove(path) })
			full, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "success":
				if rest != "" || string(full) != "private output" {
					t.Fatalf("success leaked/lost output %q %q", rest, full)
				}
			case "small failure":
				if !strings.Contains(rest, "diagnostic") || string(full) != "diagnostic" {
					t.Fatal("small diagnosis lost")
				}
			case "large failure":
				if len(raw) > 17000 || !strings.Contains(rest, "first") || !strings.Contains(rest, "last") || len(full) != 20009 {
					t.Fatal("large failure not bounded or log lost", len(raw), len(full))
				}
			}
		})
	}
}
