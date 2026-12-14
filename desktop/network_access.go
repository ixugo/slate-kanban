package desktop

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// A live context represents one period of sharing. Revoking access also
// cancels active remote streams, even when a client keeps its socket open.
type networkAccess struct {
	mu     sync.Mutex
	file   string
	active context.Context
	revoke context.CancelFunc
}

func newNetworkAccess(dir string) *networkAccess {
	a := &networkAccess{file: filepath.Join(dir, "desktop-network-access")}
	if data, err := os.ReadFile(a.file); err == nil && string(data) == "enabled\n" {
		a.active, a.revoke = context.WithCancel(context.Background())
	}
	return a
}

func (a *networkAccess) set(enabled bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if enabled == (a.active != nil) {
		return nil
	}
	if enabled {
		if err := os.WriteFile(a.file, []byte("enabled\n"), 0o600); err != nil {
			return err
		}
		a.active, a.revoke = context.WithCancel(context.Background())
		return nil
	}
	if err := os.Remove(a.file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	a.revoke()
	a.active, a.revoke = nil, nil
	return nil
}

func (a *networkAccess) current() context.Context {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.active
}

// Shared REST callers act as human users. Only the local desktop may
// approve, enable or trigger execution of scripts on this machine.
func localScheduleControl(r *http.Request) bool {
	path := strings.TrimRight(r.URL.Path, "/")
	switch r.Method {
	case http.MethodPatch:
		return strings.HasPrefix(path, "/api/v1/schedules/")
	case http.MethodPost:
		return strings.HasPrefix(path, "/api/v1/schedule-recipes/") ||
			strings.HasPrefix(path, "/api/v1/schedules/") ||
			(strings.HasPrefix(path, "/api/v1/schedule-runs/") && strings.HasSuffix(path, "/repair"))
	}
	return false
}

func (a *networkAccess) wrap(origin, settingPath string, local, public http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only the socket peer is authoritative. Ignore all proxy headers.
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if peer.Addr().Unmap() == netip.AddrFrom4([4]byte{127, 0, 0, 1}) {
			if r.URL.Path == settingPath {
				a.settings(w, r, origin)
				return
			}
			local.ServeHTTP(w, r)
			return
		}
		active := a.current()
		path := r.URL.Path
		if active == nil || localScheduleControl(r) || path == "/mcp" || strings.HasPrefix(path, "/mcp/") ||
			strings.HasPrefix(path, "/.slate-desktop/") || path == "/api/v1/update" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		stop := context.AfterFunc(active, cancel)
		defer stop()
		defer cancel()
		public.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *networkAccess) settings(w http.ResponseWriter, r *http.Request, origin string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("X-Slate-Desktop") != "network" ||
		(r.Method != http.MethodGet && (r.Method != http.MethodPost || r.Header.Get("Origin") != origin)) {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodPost {
		value := r.URL.Query().Get("enabled")
		if value != "true" && value != "false" {
			http.Error(w, "Invalid network setting", http.StatusBadRequest)
			return
		}
		if err := a.set(value == "true"); err != nil {
			http.Error(w, "Could not save network setting", http.StatusInternalServerError)
			return
		}
	}
	writeDispatchJSON(w, a.current() != nil)
}
