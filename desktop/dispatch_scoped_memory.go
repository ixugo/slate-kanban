package desktop

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// Query only locally supported feature names, never saved memory content.
// Apply flags to this formal host invocation only. Older CLI or unavailable
// feature listing falls back to the scoped prompt, not a global config edit.
func codexScopedMemoryFlags(ctx context.Context, executable, dir string) []string {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, executable, "features", "list")
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "PATH="+desktopHostPath(executable))
	cmd.WaitDelay = time.Second
	raw, err := cmd.Output()
	if err != nil {
		return nil
	}
	found := map[string]bool{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && (fields[0] == "memories" || fields[0] == "external_agent_memory_import") && (fields[len(fields)-1] == "true" || fields[len(fields)-1] == "false") {
			found[fields[0]] = true
		}
	}
	var flags []string
	for _, name := range []string{"memories", "external_agent_memory_import"} {
		if found[name] {
			flags = append(flags, "--disable", name)
		}
	}
	return flags
}
