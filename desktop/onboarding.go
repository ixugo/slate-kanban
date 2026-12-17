package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slate-kanban/internal/conf"
	"strings"
)

type setupProgress struct {
	Step  int     `json:"step"`
	IDs   []int64 `json:"ids"`
	Board int64   `json:"board,omitempty"`
}
type setupAction struct {
	Step    int             `json:"step"`
	Profile dispatchProfile `json:"profile"`
	Enable  bool            `json:"enable"`
	Board   int64           `json:"board"`
}

// Check before WireApp opens SQLite. An empty existing workspace is not a new installation.
func newDesktopDatabase(bc conf.Bootstrap) bool {
	path := strings.TrimPrefix(bc.Data.Database.Dsn, "sqlite://")
	if path == "" {
		path, _ = conf.DefaultDatabasePath()
	}
	if !filepath.IsAbs(path) {
		return false
	}
	_, dbErr := os.Stat(path)
	_, cfgErr := os.Stat(filepath.Join(bc.Runtime.ConfigDir, "desktop-dispatch.json"))
	return errors.Is(dbErr, os.ErrNotExist) && errors.Is(cfgErr, os.ErrNotExist)
}

func (d *desktopDispatch) advanceSetup(ctx context.Context, input setupAction) error {
	d.control.Lock()
	defer d.control.Unlock()
	d.mu.Lock()
	cfg := d.config
	d.mu.Unlock()
	if d.closed || cfg.Setup == nil || input.Step != cfg.Setup.Step {
		return errors.New("stale setup step")
	}
	next := *cfg.Setup
	cfg.Setup = &next
	switch input.Step {
	case 1:
		p := input.Profile
		if p.Host == "" || p.Model == "" || !p.valid(ctx) || (len(next.IDs) != 2 && len(next.IDs) != 6) || len(cfg.Profiles) != 0 {
			return &dispatchSettingsError{"profile", "invalid setup profile"}
		}
		roster, err := d.core.ListEngineers(ctx)
		if err != nil {
			return err
		}
		cfg.Profiles = make(map[int64]dispatchProfile)
		for _, e := range roster {
			for _, id := range next.IDs {
				if e.ID == id {
					cfg.Profiles[id] = p
				}
			}
		}
		if len(cfg.Profiles) != len(next.IDs) {
			return errors.New("starter roster changed")
		}
		next.Step = 2
	case 2:
		if input.Enable {
			installed := desktopHostAvailability()
			available := false
			for _, p := range cfg.Profiles {
				if p.available(ctx, installed) {
					available = true
					break
				}
			}
			if !available {
				return &dispatchSettingsError{"host", "no available agent"}
			}
			cfg.Enabled = true
		}
		next.Step = 3
	case 3:
		if input.Board == 0 {
			cfg.Setup = nil
			break
		}
		boards, err := d.core.ListBoards(ctx)
		if err != nil {
			return err
		}
		for _, b := range boards {
			if b.ID == input.Board {
				next.Board = b.ID
				next.Step = 4
				break
			}
		}
		if next.Step != 4 {
			return errors.New("unknown project")
		}
	case 4:
		next.Step = 5
	case 5:
		cfg.Setup = nil
	default:
		return errors.New("invalid step")
	}
	return d.applyConfig(cfg)
}
