package desktop

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"slate-kanban/internal/core/kanban"
)

// All configured active seats must use Codex, not only the seat that happens
// to win the current lease. An empty role has no independent pair.
func dualRoleTeam(ctx context.Context, team []*kanban.Engineer, profiles map[int64]dispatchProfile) bool {
	dev, review := false, false
	for _, e := range team {
		p := profiles[cmp.Or(e.RoleID, e.ID)]
		if p.Host == "" || p.Model == "" {
			continue
		}
		if p.Host != "codex" || !p.valid(ctx) {
			return false
		}
		if e.Kind == kanban.EngineerReview {
			review = true
		} else {
			dev = true
		}
	}
	return dev && review
}

var dualCapabilityCache struct {
	sync.Mutex
	path      string
	stat      os.FileInfo
	until     time.Time
	supported bool
}

// Probe without opening a model turn or touching user configuration.
func dualCodexCapability(ctx context.Context, dir string) bool {
	executable, err := lookupDesktopHost("codex")
	if err != nil {
		return false
	}
	info, err := os.Stat(executable)
	if err != nil {
		return false
	}
	dualCapabilityCache.Lock()
	defer dualCapabilityCache.Unlock()
	if dualCapabilityCache.path == executable && dualCapabilityCache.stat != nil && os.SameFile(info, dualCapabilityCache.stat) && info.ModTime() == dualCapabilityCache.stat.ModTime() && info.Size() == dualCapabilityCache.stat.Size() && time.Now().Before(dualCapabilityCache.until) {
		return dualCapabilityCache.supported
	}
	supported := probeDualCodex(ctx, dir, executable)
	ttl := time.Minute
	if !supported {
		ttl = 5 * time.Second
	}
	dualCapabilityCache.path, dualCapabilityCache.stat, dualCapabilityCache.until, dualCapabilityCache.supported = executable, info, time.Now().Add(ttl), supported
	return supported
}
func probeDualCodex(ctx context.Context, dir, executable string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "--version")
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	raw, err := cmd.Output()
	if err != nil {
		return false
	}
	words := strings.Fields(string(raw))
	if len(words) < 2 {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(words[1], "v"), ".")
	if len(parts) < 2 {
		return false
	}
	major, e1 := strconv.Atoi(parts[0])
	minor, e2 := strconv.Atoi(parts[1])
	if e1 != nil || e2 != nil || (major == 0 && minor < 180) {
		return false
	}
	help := exec.CommandContext(ctx, executable, "app-server", "--help")
	help.Dir = dir
	help.WaitDelay = time.Second
	out, err := help.Output()
	return err == nil && strings.Contains(string(out), "--listen") && strings.Contains(string(out), "stdio://")
}

// The default must not turn off a configured tool simply because the pair
// supports app-server. The CLI listing is config-only: no connections, model
// calls, or private server details in logs. Slate's own scoped receipt is
// replaced by the dual host; any other enabled MCP is conservatively legacy.
const (
	dualReady                = "eligible"
	dualTeamUnavailable      = "team"
	dualAppServerUnavailable = "app_server"
	dualExternalMCP          = "external_mcp"
	dualToolsUnknown         = "tools_unknown"
	dualNativeEvidence       = "native_evidence"
)

func dualHostReason(ctx context.Context, project string) string {
	if !dualCodexCapability(ctx, project) {
		return dualAppServerUnavailable
	}
	exe, err := lookupDesktopHost("codex")
	if err != nil {
		return dualAppServerUnavailable
	}
	servers, err := guardCodexServers(ctx, exe, project, nil)
	if err != nil {
		return dualToolsUnknown
	}
	for _, server := range servers {
		if server.Enabled && server.Name != "slate" {
			return dualExternalMCP
		}
	}
	return dualReady
}

func dualNativeTask(card *kanban.CardDetail, projectDescription string) bool {
	if kanban.RequiresRuntimeScreenshots(card.EvidenceType) {
		return true
	}
	// These explicit tool/environment names are not screenshot gate rules.
	// Their presence selects the unchanged host, never changes acceptance.
	return dualNativeText(card.Title + "\n" + card.Description + "\n" + projectDescription)
}

func dualNativeText(text string) bool {
	content := strings.ToLower(text)
	for _, marker := range []string{"figma", "原生桌面", "真实桌面", "原生視窗", "native desktop", "computer use", "控制电脑", "控制電腦", "运行截图", "實際截圖", "实际截图", "實機", "实机", "浏览器验收", "瀏覽器驗收", "真实浏览器", "web ui", "browser screenshot", "browser acceptance", "runtime screenshot", "actual screenshot"} {
		if strings.Contains(content, marker) {
			return true
		}
	}
	return false
}

type dualBoardDetailReader interface {
	GetBoard(context.Context, int64) (*kanban.BoardDetail, error)
}

// UI polls state frequently. Cache only the advisory view; scheduling a new
// task independently re-evaluates actual role availability and host capability.
func (d *desktopDispatch) dualEligibilityView(ctx context.Context, cfg dispatchConfig) map[int64]string {
	d.mu.Lock()
	if time.Now().Before(d.dualEligibilityUntil) && maps.Equal(d.dualEligibilityProfiles, cfg.Profiles) {
		out := maps.Clone(d.dualEligibility)
		d.mu.Unlock()
		return out
	}
	d.mu.Unlock()
	out := d.dualProjectEligibility(ctx, cfg)
	d.mu.Lock()
	d.dualEligibilityUntil = time.Now().Add(30 * time.Second)
	d.dualEligibilityProfiles = maps.Clone(cfg.Profiles)
	d.dualEligibility = maps.Clone(out)
	d.mu.Unlock()
	return out
}
func (d *desktopDispatch) dualProjectEligibility(ctx context.Context, cfg dispatchConfig) map[int64]string {
	result := map[int64]string{}
	boards, err := d.core.ListBoards(ctx)
	if err != nil {
		return result
	}
	for _, board := range boards {
		result[board.ID] = dualTeamUnavailable
		var team []*kanban.Engineer
		if reader, ok := d.core.(dualBoardDetailReader); ok {
			if detail, e := reader.GetBoard(ctx, board.ID); e == nil && detail != nil {
				team = detail.Engineers
			}
		} else if s, e := d.core.BoardSnapshot(ctx, board.ID); e == nil && s != nil {
			team = s.Engineers
		}
		if dualRoleTeam(ctx, team, cfg.Profiles) {
			if dualNativeText(board.Description) {
				result[board.ID] = dualNativeEvidence
			} else {
				result[board.ID] = dualHostReason(ctx, board.ProjectPath)
			}
		}
	}
	return result
}

// Pin the protocol before either role starts. Future recruitment, profile or
// capability changes must not silently switch an already-started card.
// Existing histories without a pin remain on the legacy path.
// Only within this desktop config directory, not a model
// supplied path, is the mode record trusted.
type dualModePin struct {
	CardID  int64  `json:"card_id"`
	BoardID int64  `json:"board_id"`
	Key     string `json:"key"`
	Dual    bool   `json:"dual"`
	Reason  string `json:"reason,omitempty"`
}

func dualModePath(root string, job dispatchJob, card *kanban.CardDetail) (string, error) {
	if root == "" {
		return "", nil
	}
	key, err := keyForBranch(strings.ToLower(card.Key))
	if err != nil {
		return "", err
	}
	project := sha256.Sum256([]byte(filepath.Clean(job.project)))
	return filepath.Join(root, fmt.Sprintf("%x", project[:8]), key, "dual-mode.json"), nil
}
func readDualModePin(root string, job dispatchJob, card *kanban.CardDetail) (dualModePin, error) {
	var pin dualModePin
	path, err := dualModePath(root, job, card)
	if err != nil {
		return pin, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return pin, err
	}
	if json.Unmarshal(b, &pin) != nil || pin.CardID != card.ID || pin.BoardID != card.BoardID || pin.Key != card.Key {
		return pin, errors.New("dual-session pin identity mismatch")
	}
	return pin, nil
}

func (d *dispatchRun) pinDualMode(ctx context.Context, job dispatchJob, card *kanban.CardDetail, fresh bool) (bool, error) {
	path, err := dualModePath(d.sessions, job, card)
	if err != nil || path == "" {
		return false, err
	}
	if b, e := os.ReadFile(path); e == nil {
		var pin dualModePin
		if json.Unmarshal(b, &pin) != nil || pin.CardID != card.ID || pin.BoardID != card.BoardID || pin.Key != card.Key {
			return false, errors.New("dual-session pin identity mismatch")
		}
		if pin.Dual && (job.profile.Host != "codex" || !dualCodexCapability(ctx, job.project)) {
			return false, errors.New("existing dual-session task requires its supported Codex host; protocol switch rejected")
		}
		if pin.Dual && pin.Reason == dualReady && dualNativeTask(card, job.projectDescription) {
			return false, errors.New("automatic dual-session task now requires native UI or external evidence; existing protocol retained, compatibility review required")
		}
		return pin.Dual, nil
	} else if !os.IsNotExist(e) {
		return false, e
	}
	if !fresh || job.review {
		return false, nil
	}
	// Pin either path even if work is interrupted before the first handoff.
	reason := dualTeamUnavailable
	if job.dualRequested && job.profile.Host == "codex" {
		if dualNativeTask(card, job.projectDescription) {
			reason = dualNativeEvidence
		} else {
			reason = dualHostReason(ctx, job.project)
		}
	}
	dual := reason == dualReady
	pin := dualModePin{CardID: card.ID, BoardID: card.BoardID, Key: card.Key, Dual: dual, Reason: reason}
	if !dual {
		slog.Info("automatic dual-session fallback to legacy host", "card", card.Key, "reason", reason)
	}
	b, e := json.Marshal(pin)
	if e != nil {
		return false, e
	}
	if e := os.MkdirAll(filepath.Dir(path), 0o700); e != nil {
		return false, e
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if e != nil {
		return false, fmt.Errorf("initialize dual-session pin: %w", e)
	}
	_, e = f.Write(b)
	e = errors.Join(e, f.Sync(), f.Close())
	return dual && e == nil, e
}
