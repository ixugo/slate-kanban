package desktop

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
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

type dualBoardDetailReader interface {
	GetBoard(context.Context, int64) (*kanban.BoardDetail, error)
}

// UI polls state frequently. Cache only the advisory view; enabling an
// option and claiming any task still re-evaluate actual role availability.
func (d *desktopDispatch) dualEligibilityView(ctx context.Context, cfg dispatchConfig) map[int64]bool {
	d.mu.Lock()
	if time.Now().Before(d.dualEligibilityUntil) && maps.Equal(d.dualEligibilityProfiles, cfg.Profiles) {
		out := maps.Clone(d.dualEligibility)
		d.mu.Unlock()
		return out
	}
	d.mu.Unlock()
	out := d.dualProjectEligibility(ctx, cfg)
	d.mu.Lock()
	d.dualEligibilityUntil = time.Now().Add(10 * time.Second)
	d.dualEligibilityProfiles = maps.Clone(cfg.Profiles)
	d.dualEligibility = maps.Clone(out)
	d.mu.Unlock()
	return out
}
func (d *desktopDispatch) dualProjectEligibility(ctx context.Context, cfg dispatchConfig) map[int64]bool {
	result := map[int64]bool{}
	boards, err := d.core.ListBoards(ctx)
	if err != nil {
		return result
	}
	capable := false
	if len(boards) > 0 {
		capable = dualCodexCapability(ctx, "")
	}
	for _, board := range boards {
		result[board.ID] = false
		if !capable {
			continue
		}
		if reader, ok := d.core.(dualBoardDetailReader); ok {
			detail, e := reader.GetBoard(ctx, board.ID)
			if e == nil && detail != nil {
				result[board.ID] = dualRoleTeam(ctx, detail.Engineers, cfg.Profiles)
			}
		} else if s, e := d.core.BoardSnapshot(ctx, board.ID); e == nil && s != nil {
			result[board.ID] = dualRoleTeam(ctx, s.Engineers, cfg.Profiles)
		}
	}
	return result
}

func (d *desktopDispatch) toggleDualSessionProject(ctx context.Context, id int64, enabled bool) error {
	d.control.Lock()
	defer d.control.Unlock()
	if d.closed {
		return errors.New("desktop dispatch is shutting down")
	}
	boards, err := d.core.ListBoards(ctx)
	if err != nil {
		return err
	}
	found := false
	for _, b := range boards {
		if b.ID == id {
			found = true
			break
		}
	}
	if !found {
		return &dispatchSettingsError{"profile", "unknown project"}
	}
	d.mu.Lock()
	cfg := d.config
	d.mu.Unlock()
	if enabled && !d.dualProjectEligibility(ctx, cfg)[id] {
		return &dispatchSettingsError{"dual_session_unavailable", "dual session requires configured development and review Codex seats and supported Codex app-server"}
	}
	cfg.DualSessionProjects = maps.Clone(cfg.DualSessionProjects)
	if enabled {
		if cfg.DualSessionProjects == nil {
			cfg.DualSessionProjects = map[int64]bool{}
		}
		cfg.DualSessionProjects[id] = true
	} else {
		delete(cfg.DualSessionProjects, id)
	}
	return d.applyConfig(cfg)
}

// Pin the protocol before either role starts. A subsequent project toggle
// must not silently switch the execution mode of an already-started card.
// Existing task histories never become dual sessions merely through enabling
// the project setting. Only within this desktop config directory, not a model
// supplied path, is the mode record trusted.
type dualModePin struct {
	CardID  int64  `json:"card_id"`
	BoardID int64  `json:"board_id"`
	Key     string `json:"key"`
	Dual    bool   `json:"dual"`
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
		return pin.Dual, nil
	} else if !os.IsNotExist(e) {
		return false, e
	}
	if !fresh || job.review || !job.dualRequested {
		return false, nil
	}
	// Unsupported unstarted cards keep the old path. The caller records why.
	if job.profile.Host != "codex" || !dualCodexCapability(ctx, job.project) {
		return false, nil
	}
	pin := dualModePin{CardID: card.ID, BoardID: card.BoardID, Key: card.Key, Dual: true}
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
	return e == nil, e
}
