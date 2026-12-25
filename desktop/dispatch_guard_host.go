package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"uuid"
)

var codexGuardFlags = []string{
	"--disable", "shell_tool",
	"--disable", "plugins",
	"--disable", "multi_agent",
	"--disable", "multi_agent_v2",
	"--disable", "skill_mcp_dependency_install",
	"--disable", "external_agent_memory_import",
	"-c", `web_search="disabled"`,
}

// Codex recursively merges MCP config maps, so overriding mcp_servers is NOT
// isolation. Discover only names via the local config-only CLI (no inference
// or server connections), disable every other enabled server and re-check
// the effective configuration. Never read/copy credentials or alter user files.
type codexGuardServer struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

func guardCodexServers(ctx context.Context, executable, dir string, flags []string) ([]codexGuardServer, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := append(append([]string{}, flags...), "mcp", "list", "--json")
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "PATH="+desktopHostPath(executable))
	cmd.WaitDelay = time.Second
	raw, err := cmd.Output()
	if err != nil {
		return nil, errors.New("scoped host could not verify Codex MCP isolation")
	}
	var listed []struct {
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
	}
	if err = json.Unmarshal(raw, &listed); err != nil || listed == nil {
		return nil, errors.New("invalid Codex MCP configuration listing")
	}
	rows := make([]codexGuardServer, 0, len(listed))
	seen := make(map[string]bool, len(listed))
	for _, server := range listed {
		if server.Name == "" || server.Enabled == nil || seen[server.Name] {
			return nil, errors.New("incomplete Codex MCP configuration listing")
		}
		seen[server.Name] = true
		rows = append(rows, codexGuardServer{Name: server.Name, Enabled: *server.Enabled})
	}
	return rows, nil
}
func safeGuardMCPName(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	}) < 0
}
func codexGuardIsolatedArgs(ctx context.Context, executable, dir, url string, tools []byte) ([]string, error) {
	flags := append([]string{}, codexGuardFlags...)
	rows, err := guardCodexServers(ctx, executable, dir, flags)
	if err != nil {
		return nil, err
	}
	// Unique name prevents an inherited server transport from merging into
	// the run-scoped HTTP server. The whole-map override must come *before*
	// explicit per-server disables (Codex applies -c overrides in order).
	// Same short capability URL means same tool names across preparation correction turns.
	digest := sha256.Sum256([]byte(url))
	name := fmt.Sprintf("slate_guard_%x", digest[:6])
	flags = append(flags, "-c", fmt.Sprintf(`mcp_servers={%s={url=%q,enabled_tools=%s}}`, name, url, tools))
	for _, s := range rows {
		if s.Name == name {
			return nil, errors.New("scoped Codex MCP name conflicts with configured server")
		}
		if !s.Enabled {
			continue
		}
		if !safeGuardMCPName(s.Name) {
			return nil, errors.New("scoped host cannot safely override a Codex MCP server name")
		}
		flags = append(flags, "-c", "mcp_servers."+s.Name+".enabled=false")
	}
	effective, err := guardCodexServers(ctx, executable, dir, flags)
	if err != nil {
		return nil, err
	}
	count := 0
	for _, s := range effective {
		if s.Enabled {
			if s.Name != name {
				return nil, errors.New("scoped Codex MCP isolation refused by host configuration")
			}
			count++
		}
	}
	if count != 1 {
		return nil, errors.New("scoped Codex MCP unavailable")
	}
	return flags, nil
}

func claudeGuardArgs(url string, tools []string) []string {
	// Restricted mode keeps managed settings and system policy, suppresses
	// local user/project settings and code tools; empty built-ins means no Read.
	return []string{"--restricted", "--disable-slash-commands", "--permission-mode", "dontAsk", "--strict-mcp-config", "--mcp-config",
		fmt.Sprintf(`{"mcpServers":{"slate":{"type":"http","url":%q}}}`, url), "--tools", "", "--allowedTools", "mcp__slate__" + strings.Join(tools, ",mcp__slate__")}
}
func piGuardArgs(host string, tools []string) []string {
	args := []string{"--no-skills", "--no-extensions", "--no-context-files"}
	if host == "pi" {
		args = append(args, "--no-mcp", "--no-builtin-tools", "--no-prompt-templates")
	} else {
		// OMP's --no-tools also disables the required explicitly loaded
		// extension. Restrict discovered MCP to a unique absent server instead.
		args = append(args, "--no-rules", "--no-lsp", "--no-pty", "--only-mcp", "slate_guard_disabled_"+strings.ReplaceAll(uuid.NewV4().String(), "-", ""))
	}
	return append(args, "--tools", strings.Join(tools, ","))
}
