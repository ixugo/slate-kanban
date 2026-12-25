package desktop

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"slate-kanban/internal/core/kanban"
)

type desktopDispatch struct {
	dualEligibilityUntil    time.Time
	dualEligibilityProfiles map[int64]dispatchProfile
	dualEligibility         map[int64]string
	core                    dispatchCore
	host                    dispatchHost
	text                    func() desktopText
	path                    string
	file                    string
	actor                   kanban.Actor

	// hosts 登记本应用启动的宿主进程，退出时兜底清理，启动时清扫上次遗留的孤儿。
	hosts       *hostTracker
	transcripts dispatchTranscripts
	control     sync.Mutex
	closed      bool
	cancel      context.CancelFunc
	done        chan struct{}
	settings    chan dispatchSettingsUpdate
	mu          sync.Mutex
	config      dispatchConfig
	status      map[int64]engineerStatus
	failure     string
}

type dispatchState struct {
	DualSessionAutomatic        bool                     `json:"dual_session_automatic"`
	DualSessionProjectReasons   map[int64]string         `json:"dual_session_project_reasons"`
	DualSessionEligibleProjects map[int64]bool           `json:"dual_session_eligible_projects"`
	Members                     []engineerStatus         `json:"members,omitempty"`
	Config                      dispatchConfig           `json:"config"`
	Hosts                       []availableHost          `json:"hosts"`
	Status                      map[int64]engineerStatus `json:"status"`
	Failure                     string                   `json:"failure,omitempty"`
	Engineers                   []*kanban.Engineer       `json:"engineers"`
}

// newDesktopDispatch 恢复本机的全局调度设置，只在已启用时启动调度循环。
func newDesktopDispatch(core dispatchCore, dir string, text func() desktopText) *desktopDispatch {
	d := &desktopDispatch{
		core: core, host: localDispatchHost, text: text,
		path: "/.slate-desktop/" + rand.Text(), file: filepath.Join(dir, "desktop-dispatch.json"),
		status: make(map[int64]engineerStatus),
		hosts:  newHostTracker(filepath.Join(dir, "desktop-dispatch-hosts.json")),
	}
	d.hosts.sweepStale()
	d.transcripts.initMetrics(filepath.Join(dir, "desktop-dispatch-metrics.json"))
	cfg, err := loadDispatchConfig(d.file)
	if err != nil {
		d.failure = "settings"
	}
	d.config = cfg
	if d.core != nil && err == nil {
		d.core.PauseDesktop(!cfg.Enabled)
	}
	if cfg.Enabled {
		d.start(cfg)
	}
	return d
}

// loadDispatchConfig 兼容按看板保存的旧设置。旧工具绑定仍可编辑，但没有模型，必须由用户重新配置、启用全局调度。
func loadDispatchConfig(file string) (dispatchConfig, error) {
	cfg := dispatchConfig{Profiles: make(map[int64]dispatchProfile)}
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	var stored struct {
		DualSessionProjects map[int64]bool               `json:"dual_session_projects,omitempty"`
		DisabledProjects    map[int64]bool               `json:"disabled_projects,omitempty"`
		Verification        map[int64]verificationPolicy `json:"verification,omitempty"`
		Setup               *setupProgress               `json:"setup,omitempty"`
		Profiles            map[int64]dispatchProfile    `json:"profiles"`
		Enabled             bool                         `json:"enabled"`
		BoardID             int64                        `json:"board_id"`
		Hosts               map[int64]string             `json:"hosts"`
	}
	if err := json.Unmarshal(raw, &stored, json.RejectUnknownMembers(true)); err != nil {
		return cfg, err
	}
	if stored.Profiles == nil && (stored.BoardID != 0 || stored.Hosts != nil) {
		for id, host := range stored.Hosts {
			cfg.Profiles[id] = dispatchProfile{Host: host}
		}
		return cfg, nil
	}
	if stored.Profiles != nil {
		cfg.Profiles = stored.Profiles
	}
	cfg.DisabledProjects = stored.DisabledProjects
	cfg.DualSessionProjects = stored.DualSessionProjects
	cfg.Verification = stored.Verification
	cfg.Setup = stored.Setup
	cfg.Enabled = stored.Enabled
	return cfg, nil
}

// dispatchSettingsError 是保存派发设置时可以告诉用户的失败原因。
// code 是稳定的英文标识，前端据此显示对应语言的具体提示；message 只给日志和排查用。
type dispatchSettingsError struct{ code, message string }

func (e *dispatchSettingsError) Error() string { return e.message }

// dispatchSettingsCode 取出错误对应的原因标识，没有归类的错误返回空串。
func dispatchSettingsCode(err error) string {
	if se, ok := errors.AsType[*dispatchSettingsError](err); ok {
		return se.code
	}
	if errors.Is(err, errDispatchTemplate) {
		return "template"
	}
	if errors.Is(err, errHostUnavailable) {
		return "host"
	}
	return ""
}

// desktopHostAvailability 检查本机安装的四种工具，供状态展示和 worker 使用同一判断规则。
func desktopHostAvailability() map[string]bool {
	installed := make(map[string]bool, len(desktopHosts))
	for _, host := range desktopHosts {
		_, err := lookupDesktopHost(host.id)
		installed[host.id] = err == nil
	}
	return installed
}

// A missing entry means enabled, including projects created before this setting.
func (d *desktopDispatch) toggleProject(ctx context.Context, id int64, enabled bool) error {
	d.control.Lock()
	defer d.control.Unlock()
	if d.closed {
		return errors.New("desktop dispatch is shutting down")
	}
	boards, err := d.core.ListBoards(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(boards, func(b *kanban.Board) bool { return b.ID == id }) {
		return &dispatchSettingsError{"profile", "unknown project"}
	}
	d.mu.Lock()
	cfg := d.config
	d.mu.Unlock()
	cfg.DisabledProjects = maps.Clone(cfg.DisabledProjects)
	if enabled {
		delete(cfg.DisabledProjects, id)
	} else {
		if cfg.DisabledProjects == nil {
			cfg.DisabledProjects = make(map[int64]bool)
		}
		cfg.DisabledProjects[id] = true
	}
	return d.applyConfig(cfg)
}

// toggle 启停全局调度。启用时至少有一位可用工程师，不再要求选择看板。
func (d *desktopDispatch) toggle(ctx context.Context, enabled bool) error {
	d.control.Lock()
	defer d.control.Unlock()
	if d.closed {
		return errors.New("desktop dispatch is shutting down")
	}
	d.mu.Lock()
	cfg := d.config
	d.mu.Unlock()
	if enabled && !cfg.Enabled {
		engineers, err := d.core.ListEngineers(ctx)
		if err != nil {
			return &dispatchSettingsError{"engineer", "engineer roster is unavailable"}
		}
		installed := desktopHostAvailability()
		if !slices.ContainsFunc(engineers, func(e *kanban.Engineer) bool { return cfg.Profiles[e.ID].available(ctx, installed) }) {
			return &dispatchSettingsError{"host", "enabled dispatch needs at least one available engineer"}
		}
	}
	cfg.Enabled = enabled
	return d.applyConfig(cfg)
}

// setProfile 保存一位工程师的本机执行配置，不覆盖其他工程师或启停状态。
func (d *desktopDispatch) setProfile(ctx context.Context, id int64, profile dispatchProfile) error {
	d.control.Lock()
	defer d.control.Unlock()
	if d.closed {
		return errors.New("desktop dispatch is shutting down")
	}
	if !profile.valid(ctx) {
		return &dispatchSettingsError{"profile", "invalid host, model or effort"}
	}
	engineers, err := d.core.ListEngineers(ctx)
	if err != nil || !slices.ContainsFunc(engineers, func(e *kanban.Engineer) bool { return e.ID == id }) {
		return &dispatchSettingsError{"engineer", "engineer is unavailable"}
	}
	d.mu.Lock()
	cfg := d.config
	cfg.Profiles = maps.Clone(cfg.Profiles)
	d.mu.Unlock()
	if profile == (dispatchProfile{}) {
		delete(cfg.Profiles, id)
	} else {
		cfg.Profiles[id] = profile
	}
	return d.applyConfig(cfg)
}

// applyConfig 在控制锁内原子保存配置，再更新内存状态与调度循环。配置 map 发布后不再修改。
func (d *desktopDispatch) applyConfig(cfg dispatchConfig) error {
	d.mu.Lock()
	same := maps.Equal(cfg.DualSessionProjects, d.config.DualSessionProjects) && maps.Equal(cfg.DisabledProjects, d.config.DisabledProjects) && maps.Equal(cfg.Verification, d.config.Verification) && cfg.Setup == d.config.Setup && cfg.Enabled == d.config.Enabled && maps.Equal(cfg.Profiles, d.config.Profiles) && d.failure == ""
	d.mu.Unlock()
	if same {
		return nil
	}
	if err := saveDispatchConfig(d.file, cfg); err != nil {
		return &dispatchSettingsError{"save", "could not save desktop settings"}
	}
	if !cfg.Enabled {
		d.stop()
	}
	if d.core != nil {
		d.core.PauseDesktop(!cfg.Enabled)
	}
	d.mu.Lock()
	d.config, d.failure = cfg, ""
	if !cfg.Enabled {
		clear(d.status)
	}
	d.mu.Unlock()
	if cfg.Enabled {
		if d.cancel == nil {
			d.start(cfg)
		} else {
			// 等待调度循环应用新的配置；已在运行的任务继续原 profile，下一次领取前切换。
			change := dispatchSettingsUpdate{config: cfg, applied: make(chan struct{})}
			select {
			case d.settings <- change:
			case <-d.done:
				return errors.New("desktop dispatch stopped")
			}
			select {
			case <-change.applied:
			case <-d.done:
				return errors.New("desktop dispatch stopped")
			}
		}
	}
	return nil
}

// start 创建唯一的全局调度循环，工程师名册和任务状态由循环自行刷新。
func (d *desktopDispatch) start(cfg dispatchConfig) {
	ctx, cancel := context.WithCancel(withHostTracker(context.Background(), d.hosts))
	done := make(chan struct{})
	d.cancel, d.done = cancel, done
	d.settings = make(chan dispatchSettingsUpdate)
	run := &dispatchRun{
		structuredReceipts: true,
		verification:       d.verificationForBoard,
		core:               d.core, config: cfg, host: d.host, prepareHost: d.host, text: d.text, settings: d.settings,
		sessions:    filepath.Join(filepath.Dir(d.file), "desktop-dispatch-sessions"),
		transcripts: &d.transcripts,
		update: func(id int64, status engineerStatus) {
			d.mu.Lock()
			if status.State == "idle" {
				delete(d.status, id)
			} else {
				d.status[id] = status
			}
			d.mu.Unlock()
		},
	}
	go func() {
		defer close(done)
		run.run(ctx)
		if ctx.Err() == nil {
			d.mu.Lock()
			d.failure = "stopped"
			d.mu.Unlock()
		}
	}()
}

// stop 等待调度循环及全部工程师退出之后才返回，避免再次启用时重复启动。
func (d *desktopDispatch) stop() {
	if d.cancel != nil {
		d.cancel()
		<-d.done
		d.cancel, d.done, d.settings = nil, nil, nil
	}
}

// close 在应用退出时停止派发：取消运行中的宿主，并强制清掉登记在册但仍存活的宿主进程树。
func (d *desktopDispatch) close() {
	d.control.Lock()
	defer d.control.Unlock()
	d.closed = true
	d.transcripts.closeStreams()
	d.stop()
	d.hosts.killAll()
}

func saveDispatchConfig(file string, cfg dispatchConfig) error {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".dispatch-settings-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// state 返回全部工程师的本机配置和可用性，同时保留执行中、退避等运行状态。
func (d *desktopDispatch) state(ctx context.Context) dispatchState {
	d.mu.Lock()
	state := dispatchState{DualSessionAutomatic: true, DualSessionEligibleProjects: map[int64]bool{}, DualSessionProjectReasons: map[int64]string{}, Config: d.config, Failure: d.failure, Status: make(map[int64]engineerStatus), Engineers: []*kanban.Engineer{}}
	statuses := maps.Clone(d.status)
	d.mu.Unlock()
	installed := desktopHostAvailability()
	for _, host := range desktopHosts {
		state.Hosts = append(state.Hosts, availableHost{ID: host.id, Name: host.name, Available: installed[host.id], Efforts: host.efforts})
	}
	engineers, err := d.core.ListEngineers(ctx)
	if err != nil {
		state.Failure = "engineer"
		return state
	}
	state.Engineers = engineers
	state.DualSessionProjectReasons = d.dualEligibilityView(ctx, state.Config)
	for id, reason := range state.DualSessionProjectReasons {
		state.DualSessionEligibleProjects[id] = reason == dualReady
	}
	for _, status := range statuses {
		if status.RoleID != 0 && status.State != "idle" {
			state.Members = append(state.Members, status)
		}

	}
	for _, engineer := range engineers {
		status := statuses[engineer.ID]
		if status.RoleID != 0 {
			status = engineerStatus{}
		}
		status.Available = state.Config.Profiles[engineer.ID].available(ctx, installed)
		if status.State == "" {
			status.State = "idle"
		}
		state.Status[engineer.ID] = status
	}
	return state
}

func (d *desktopDispatch) script(origin string) string {
	return fmt.Sprintf(`(() => {
		if (location.origin !== %q) return;
		window.slateDesktopDispatch = %q;
		window.dispatchEvent(new Event("slate-desktop-dispatch"));
	})()`, origin, d.path)
}

// wrap 通过桌面专有桥接路径提供全局设置、模型目录和任务终端，所有写请求核对来源。
func (d *desktopDispatch) wrap(origin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != d.path {
			next.ServeHTTP(w, req)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		// A bare website does not receive the capability path. Also reject
		// cross-origin requests, including writes from embedded sites.
		if req.Header.Get("X-Slate-Desktop") != "dispatch" ||
			(req.Method != http.MethodGet && req.Header.Get("Origin") != origin) ||
			(req.Header.Get("Origin") != "" && req.Header.Get("Origin") != origin) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		switch req.Method {
		case http.MethodGet:
			query := req.URL.Query()
			boardID, _ := strconv.ParseInt(query.Get("board_id"), 10, 64)
			if query.Has("card_id") {
				cardID, err := strconv.ParseInt(query.Get("card_id"), 10, 64)
				if err != nil || cardID <= 0 || boardID <= 0 {
					http.Error(w, "Invalid board or card ID", http.StatusBadRequest)
					return
				}
				runID, _ := strconv.ParseUint(query.Get("run_id"), 10, 64)
				key := dispatchTranscriptKey{boardID, cardID}
				if req.Header.Get("Accept") == "application/x-ndjson" {
					d.transcripts.stream(w, req, key, runID)
					return
				}
				writeDispatchJSON(w, d.transcripts.view(key, runID))
				return
			}
			if query.Has("host") {
				host := query.Get("host")
				if dispatchHostSpec(host) == nil {
					http.Error(w, "Invalid host", http.StatusBadRequest)
					return
				}
				writeDispatchJSON(w, listDispatchModels(req.Context(), host))
				return
			}
			writeDispatchJSON(w, d.state(req.Context()))
		case http.MethodPost:
			var input setupAction
			if json.UnmarshalRead(http.MaxBytesReader(w, req.Body, 4096), &input, json.RejectUnknownMembers(true)) != nil {
				http.Error(w, "Invalid onboarding request", 400)
				return
			}
			d.writeSettingsResult(w, req, d.advanceSetup(req.Context(), input))
		case http.MethodPut:
			var input struct {
				Enabled *bool `json:"enabled"`
			}
			if err := json.UnmarshalRead(http.MaxBytesReader(w, req.Body, 32<<10), &input, json.RejectUnknownMembers(true)); err != nil || input.Enabled == nil {
				http.Error(w, "Invalid settings", http.StatusBadRequest)
				return
			}
			d.writeSettingsResult(w, req, d.toggle(req.Context(), *input.Enabled))
		case http.MethodPatch:
			// Older clients cannot silently turn off automatic selection.
			if req.URL.Query().Has("dual_session") {
				d.writeSettingsResult(w, req, &dispatchSettingsError{"dual_session_automatic", "new task session mode is chosen automatically from recruited roles"})
				return
			}
			if req.URL.Query().Has("project") {
				id, err := strconv.ParseInt(req.URL.Query().Get("project"), 10, 64)
				var input struct {
					Enabled *bool `json:"enabled"`
				}
				if err != nil || id <= 0 || json.UnmarshalRead(http.MaxBytesReader(w, req.Body, 4096), &input, json.RejectUnknownMembers(true)) != nil || input.Enabled == nil {
					http.Error(w, "Invalid project settings", 400)
					return
				}
				d.writeSettingsResult(w, req, d.toggleProject(req.Context(), id, *input.Enabled))
				return
			}
			if req.URL.Query().Has("verification") {
				id, err := strconv.ParseInt(req.URL.Query().Get("verification"), 10, 64)
				var policy verificationPolicy
				if err != nil || id <= 0 || json.UnmarshalRead(http.MaxBytesReader(w, req.Body, 4096), &policy, json.RejectUnknownMembers(true)) != nil {
					http.Error(w, "Invalid project verification", 400)
					return
				}
				d.writeSettingsResult(w, req, d.setVerification(req.Context(), id, policy))
				return
			}
			id, err := strconv.ParseInt(req.URL.Query().Get("engineer_id"), 10, 64)
			var profile dispatchProfile
			if err != nil || id <= 0 || json.UnmarshalRead(http.MaxBytesReader(w, req.Body, 32<<10), &profile, json.RejectUnknownMembers(true)) != nil {
				http.Error(w, "Invalid engineer settings", http.StatusBadRequest)
				return
			}
			d.writeSettingsResult(w, req, d.setProfile(req.Context(), id, profile))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

// writeSettingsResult 返回操作后的全局状态，或可供前端本地化的设置错误。
func (d *desktopDispatch) writeSettingsResult(w http.ResponseWriter, req *http.Request, err error) {
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		writeDispatchJSON(w, map[string]string{"error": err.Error(), "code": dispatchSettingsCode(err)})
		return
	}
	writeDispatchJSON(w, d.state(req.Context()))
}

// writeDispatchJSON 写出私有桥接的响应；客户端断开等写入错误只记录错误本身。
func writeDispatchJSON(w http.ResponseWriter, value any) {
	if err := json.MarshalWrite(w, value); err != nil {
		slog.Debug("desktop dispatch bridge response failed", "error", err)
	}
}
