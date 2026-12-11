//go:build slate_desktop && embed_web && slate_mygo && (darwin || linux || windows)

package desktop

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"runtime"
	"strconv"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type nativeBoard struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}
type nativeAgent struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Profile   string `json:"profile"`
	Status    string `json:"status"`
	Available bool   `json:"available"`
	Activity  string `json:"activity"`
}
type nativeDispatch struct {
	Visible  bool          `json:"visible"`
	Enabled  bool          `json:"enabled"`
	Live     bool          `json:"live"`
	CanStart bool          `json:"canStart"`
	Pending  bool          `json:"pending"`
	Error    string        `json:"error"`
	Rows     []nativeAgent `json:"rows"`
}
type nativeSnapshot struct {
	BrowserError     string            `json:"browserError"`
	BrowserPending   bool              `json:"browserPending"`
	Sequence         int64             `json:"sequence"`
	Ready            bool              `json:"ready"`
	Route            string            `json:"route"`
	BoardID          int64             `json:"boardId"`
	AgentsSearch     string            `json:"agentsSearch"`
	Boards           []nativeBoard     `json:"boards"`
	Lang             string            `json:"lang"`
	Theme            string            `json:"theme"`
	Port             int               `json:"port"`
	Logout           bool              `json:"logout"`
	Version          string            `json:"version"`
	Update           bool              `json:"update"`
	CheckState       string            `json:"checkState"`
	ShowUpdateDialog bool              `json:"showUpdateDialog"`
	Checking         bool              `json:"checking"`
	Labels           map[string]string `json:"labels"`
	Dispatch         nativeDispatch    `json:"dispatch"`
}

func (data nativeSnapshot) text(key, fallback string) string {
	if value := data.Labels[key]; value != "" {
		return value
	}
	return fallback
}

type nativeAction struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

var nativeActionEvent = mygo.NewEvent[nativeAction]("slate:native-action")

type nativeShell struct {
	lastSequence int64
	window       *mygo.Window
	web          *ui.Signal[*mygo.WebView]
	state        *ui.Signal[nativeSnapshot]
	sidebar      *ui.Signal[bool]
	settings     *ui.Signal[bool]
	tab          *ui.Signal[string]
}

func newNativeShell() *nativeShell {
	return &nativeShell{
		web:      ui.NewSignal[*mygo.WebView](nil),
		state:    ui.NewSignalFunc(nativeSnapshot{}, func(a, b nativeSnapshot) bool { return reflect.DeepEqual(a, b) }),
		sidebar:  ui.NewSignal(true),
		settings: ui.NewSignal(false),
		tab:      ui.NewSignal("general"),
	}
}

// NativeShellBridge only accepts display snapshots from MyGo's trusted page.
// All business reads and mutations continue through the existing React/Go API.
// IPC can be delivered on worker goroutines: update native signals only
// through Window.Update, and ignore an older snapshot arriving out of order.
type NativeShellBridge struct{ shell *nativeShell }

func (b *NativeShellBridge) Snapshot(ctx context.Context, next nativeSnapshot) {
	a := b.shell
	if a.window == nil {
		return
	}
	a.window.Update(func() {
		if ctx.Err() != nil || !a.acceptSequence(next.Sequence) {
			return
		}
		next.Sequence = 0
		if !next.Ready {
			a.settings.Set(false)
			a.state.Set(nativeSnapshot{})
			return
		}
		a.state.Set(next)
		if next.ShowUpdateDialog {
			a.settings.Set(false)
		}
		switch next.Theme {
		case "light", "dark", "system":
			if mygo.Theme.Source() != mygo.ThemeSource(next.Theme) {
				mygo.Theme.SetSource(mygo.ThemeSource(next.Theme))
			}
		}
	})
}

func (a *nativeShell) acceptSequence(sequence int64) bool {
	if sequence <= a.lastSequence {
		return false
	}
	a.lastSequence = sequence
	return true
}

func (a *nativeShell) reset() {
	a.window.Update(func() {
		a.lastSequence = 0
		a.state.Set(nativeSnapshot{})
		a.settings.Set(false)
	})
}

func (a *nativeShell) send(kind, value string) {
	if !a.state.Peek().Ready {
		return
	}
	if view := a.web.Peek(); view != nil {
		if err := nativeActionEvent.EmitPage(view.Page(), nativeAction{Kind: kind, Value: value}); err != nil {
			slog.Warn("Slate native shell action", "kind", kind, "error", err)
		}
	}
}
func (a *nativeShell) navigate(path string) { a.send("navigate", path) }
func (a *nativeShell) openSettings(tab string) {
	if !a.state.Peek().Ready {
		return
	}
	a.tab.Set(tab)
	a.settings.Set(true)
}
func (a *nativeShell) openExternal(url string) {
	go func() {
		if err := mygo.Shell.OpenExternal(url); err != nil {
			slog.Warn("Slate open browser", "err", err)
		}
	}()
}

var (
	nativeFill     = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch))
	nativeMuted    = s.Of(s.TextColor(s.Palette.TextMuted), s.FontSize(12))
	nativeItem     = s.Of(s.Height(34), s.Padding(6, 9), s.Gap(9), s.Radius(7), s.Justify(s.Start), s.Align(s.Center), s.BorderWidth(0), s.Background(s.Transparent), s.Hover(s.Background(s.Palette.Border)))
	nativeSelected = s.Of(nativeItem, s.Background(s.Palette.Border), s.FontWeight(s.Semibold))
	nativeDivider  = s.Of(s.Height(1), s.Background(s.Palette.Border), s.NoShrink(true))
)

func iconPath(path string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">` + path + `</svg>`))
}

var nativeIcons = map[string]*ui.SVG{
	"chat":      iconPath(`<path d="M21 15a3 3 0 0 1-3 3H8l-5 3V6a3 3 0 0 1 3-3h12a3 3 0 0 1 3 3z"/>`),
	"review":    iconPath(`<rect x="5" y="5" width="14" height="16" rx="2"/><rect x="9" y="2" width="6" height="5" rx="1"/><path d="m9 14 2 2 4-4"/>`),
	"projects":  iconPath(`<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>`),
	"folder":    iconPath(`<path d="M3 7a2 2 0 0 1 2-2h5l2 2h7a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`),
	"agents":    iconPath(`<rect x="4" y="7" width="16" height="13" rx="3"/><path d="M12 7V3m-2 0h4M8 13h.1m7.9 0h.1M1 13v3m22-3v3"/>`),
	"schedules": iconPath(`<rect x="3" y="5" width="18" height="16" rx="2"/><path d="M7 3v4m10-4v4M3 11h18m-9 2v3l2 2"/>`),
	"settings":  iconPath(`<circle cx="12" cy="12" r="3"/><path d="m10 2 4 0 1 3 3 1 3 2-1 3v2l1 3-3 2-3 1-1 3h-4l-1-3-3-1-3-2 1-3v-2L3 8l3-2 3-1z"/>`),
	"plus":      iconPath(`<path d="M12 5v14M5 12h14"/>`),
	"sidebar":   iconPath(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M9 4v16"/>`),
	"update":    iconPath(`<path d="M12 3v12m-5-5 5 5 5-5M4 17v4h16v-4"/>`),
}

func nativeIcon(name string) {
	if icon := nativeIcons[name]; icon != nil {
		ui.Icon(icon).Style(s.Width(16), s.Height(16), s.NoShrink(true))
	}
}
func nativeNavButton(name, title string, selected bool, click func()) ui.Element {
	style := nativeItem
	if selected {
		style = nativeSelected
	}
	return ui.ButtonBase().Label(title).Style(style, s.MinWidth(0), s.NoShrink(true)).OnClick(click).Children(func() {
		nativeIcon(name)
		ui.Text(title).Style(s.SingleLine(true), s.FontSize(13))
	})
}
func nativeSmallButton(name, title string, click func()) ui.Element {
	return ui.ButtonBase().Label(title).Tooltip(title).Style(nativeItem, s.Width(32), s.NoShrink(true), s.Justify(s.Center), s.Padding(5)).OnClick(click).Children(func() { nativeIcon(name) })
}
func (a *nativeShell) view() {
	c := ui.Current()
	// GTK popover theme can become transparent under some compositors. The
	// in-window MyGo menu is still native (not HTML) and stays legible.
	if runtime.GOOS == "linux" {
		c.SetMenuPresentation(ui.PopoverMenus)
	}
	bar := c.TitleBar()
	ui.Column().Style(nativeFill).Children(func() {
		ui.Row().DragWindow().Style(s.Dynamic(func() s.Attr {
			b := bar.Get()
			left := float32(8)
			right := float32(8)
			if runtime.GOOS == "darwin" {
				left += b.Left
				right += b.Right
			}
			return s.Of(s.Height(max(float32(42), b.Height)), s.Padding(0, right, 0, left), s.Align(s.Center), s.Gap(8), s.Background(s.Palette.Surface), s.NoShrink(true))
		})).Children(func() {
			ui.Dynamic(func() {
				data := a.state.Get()
				label := data.text("expand", "Expand sidebar")
				if a.sidebar.Get() {
					label = data.text("collapse", "Collapse sidebar")
				}
				nativeSmallButton("sidebar", label, func() { a.sidebar.Set(!a.sidebar.Peek()) })
			})
		})
		ui.Box().Style(nativeDivider)
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			ui.Column().Hidden(func() bool { return !a.sidebar.Get() || !a.state.Get().Ready }).Style(s.Width(224), s.NoShrink(true), s.Background(s.Palette.Surface), s.Padding(12, 8), s.Gap(5)).Children(func() {
				ui.Dynamic(func() { a.navigation(a.state.Get()) })
			})
			ui.Box().Hidden(func() bool { return !a.sidebar.Get() || !a.state.Get().Ready }).Style(s.Width(1), s.Background(s.Palette.Border), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				ui.Dynamic(func() {
					data := a.state.Get()
					if data.Ready && data.Dispatch.Visible {
						a.agentMonitor(data)
					}
				})
				ui.Dynamic(func() {
					if view := a.web.Get(); view != nil {
						ui.WebView(view).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
					}
				})
			})
		})
	})
	ui.Dialog(a.settings, func(panel ui.Element) {
		panel.Style(s.Width(528), s.MaxWidth(620), s.Padding(20), s.Gap(15))
		ui.Dynamic(func() { a.preferences(a.state.Get()) })
	})
}

func (a *nativeShell) navigation(data nativeSnapshot) {
	label := data.text
	chatPath := "/chat"
	if data.BoardID > 0 {
		chatPath += "?board=" + strconv.FormatInt(data.BoardID, 10)
	}
	nativeNavButton("chat", label("chat", "Chat"), data.Route == "/chat", func() { a.navigate(chatPath) })
	nativeNavButton("review", label("review", "Review"), data.Route == "/review", func() { a.navigate("/review") })
	ui.Row().Style(s.Align(s.Center), s.Gap(3)).ContextMenu(func(m *ui.Menu) { m.Item(label("newProject", "New project")).OnClick(func() { a.send("create", "") }) }).Children(func() {
		nativeNavButton("projects", label("projects", "Projects"), data.Route == "/", func() { a.navigate("/") }).Style(s.Grow(1), s.NoShrink(false))
		nativeSmallButton("plus", label("newProject", "New project"), func() { a.send("create", "") })
	})
	ui.ScrollView().Style(s.MaxHeight(320), s.MinHeight(0), s.Grow(0), s.Padding(0, 0, 0, 8), s.Gap(2)).Children(func() {
		for _, board := range data.Boards {
			path := fmt.Sprintf("/b/%d", board.ID)
			ui.Row().Style(s.Align(s.Center), s.Gap(2)).ContextMenu(func(m *ui.Menu) {
				m.Item(label("newProject", "New project")).OnClick(func() { a.send("create", "") })
				m.Item(label("projectSettings", "Project settings")).OnClick(func() { a.navigate(path + "/settings") })
			}).Children(func() {
				nativeNavButton("folder", board.Name, data.BoardID == board.ID, func() { a.navigate(path) }).Style(s.Grow(1), s.NoShrink(false))
				if data.BoardID == board.ID {
					nativeSmallButton("settings", label("projectSettings", "Project settings"), func() { a.navigate(path + "/settings") })
				}
			})
		}
	})
	nativeNavButton("agents", label("agents", "Agents"), data.Route == "/agents", func() { a.navigate("/agents" + data.AgentsSearch) })
	nativeNavButton("schedules", label("schedules", "Scheduled tasks"), data.Route == "/schedules", func() { a.navigate("/schedules") })
	ui.Spacer()
	ui.Box().Style(nativeDivider)
	if data.Update {
		nativeNavButton("update", label("checkUpdate", "Check for updates"), false, func() { a.send("showUpdate", "") })
	}
	nativeNavButton("settings", label("settings", "Settings"), false, func() { a.openSettings("general") })
}

func (a *nativeShell) agentMonitor(data nativeSnapshot) {
	d := data.Dispatch
	label := data.text
	ui.Column().Style(s.NoShrink(true), s.Padding(12, 18), s.Gap(8), s.Background(s.Palette.Surface)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			color := s.Hex("#dc6268")
			status := label("disabled", "Disabled")
			if d.Live {
				color = s.Hex("#27a86a")
				status = label("enabled", "Enabled")
			}
			ui.Box().Style(s.Width(9), s.Height(9), s.Radius(5), s.Background(color))
			ui.Text(label("dispatch", "Agent dispatch")).Style(s.FontWeight(s.Semibold), s.FontSize(14))
			ui.Text(status).Style(nativeMuted)
			ui.Spacer()
			toggle := label("start", "Enable")
			if d.Enabled {
				toggle = label("stop", "Disable")
			}
			ui.Button(toggle).Disabled(d.Pending || (!d.Enabled && !d.CanStart)).OnClick(func() { a.send("toggleDispatch", strconv.FormatBool(!d.Enabled)) })
		})
		if !d.CanStart {
			ui.Text(label("configure", "Configure a local tool and model.")).Style(nativeMuted)
		}
		ui.ScrollView().Style(s.MaxHeight(160), s.Grow(0), s.Gap(4)).Children(func() {
			for _, agent := range d.Rows {
				ui.Row().Style(s.Padding(5, 0), s.Gap(10), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(agent.Name).Style(s.FontWeight(s.Medium), s.SingleLine(true))
						ui.Text(agent.Profile).Style(nativeMuted, s.SingleLine(true))
						if agent.Activity != "" {
							ui.Text(agent.Activity).Style(nativeMuted, s.SingleLine(true))
						}
					})
					color := s.Palette.TextMuted
					if agent.Available {
						color = s.Hex("#228c5b")
					}
					ui.Text(agent.Status).Style(s.FontSize(12), s.TextColor(color))
				})
			}
		})
		if d.Error != "" {
			ui.Text(d.Error).Style(s.TextColor(s.Palette.Danger), s.FontSize(12))
		}
	})
	ui.Box().Style(nativeDivider)
}

func (a *nativeShell) preferences(data nativeSnapshot) {
	label := data.text
	ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(label("settings", "Settings")).Style(s.FontWeight(s.Bold), s.FontSize(18))
		ui.Spacer()
		ui.Button("×").Label(label("close", "Close")).OnClick(func() { a.settings.Set(false) })
	})
	ui.Box().Style(nativeDivider)
	ui.Row().Style(s.Gap(16), s.Align(s.Start)).Children(func() {
		ui.Column().Style(s.Width(140), s.Gap(6)).Children(func() {
			for _, tab := range []string{"general", "templates", "skills", "about"} {
				nativeNavButton("", label(tab, tab), a.tab.Get() == tab, func() {
					if tab == "templates" || tab == "skills" {
						a.settings.Set(false)
						a.navigate("/preferences/" + tab)
						return
					}
					a.tab.Set(tab)
				})
			}
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(10)).Children(func() {
			if a.tab.Get() == "about" {
				ui.Text("Slate").Style(s.FontSize(23), s.FontWeight(s.Bold))
				ui.Text(label("intro", "Slate project management")).Style(nativeMuted)
				ui.Text(label("version", "Version") + "  " + data.Version)
				ui.Button("GitHub").OnClick(func() { a.openExternal("https://github.com/ixugo/slate-kanban") })
				ui.Button(label("checkUpdate", "Check for updates")).Disabled(data.Checking).OnClick(func() { a.send("checkUpdate", "") })
				if data.CheckState != "" {
					ui.Text(data.CheckState).Style(nativeMuted)
				}
				return
			}
			ui.Text(label("language", "Language")).Style(s.FontWeight(s.Medium))
			ui.PopoverMenuButton(languageName(data.Lang), func(m *ui.Menu) {
				for _, code := range []string{"zh-CN", "zh-TW", "en", "ja"} {
					m.Item(languageName(code)).Radio(data.Lang == code).OnClick(func() { a.send("language", code) })
				}
			})
			ui.Text(label("theme", "Theme")).Style(s.FontWeight(s.Medium))
			ui.PopoverMenuButton(label(data.Theme, "System"), func(m *ui.Menu) {
				for _, choice := range []string{"light", "dark", "system"} {
					m.Item(label(choice, choice)).Radio(data.Theme == choice).OnClick(func() { a.send("theme", choice) })
				}
			})
			ui.Text(fmt.Sprintf("%s  %d", label("port", "Listening port"), data.Port))
			ui.Button(label("browser", "Open in browser")).Disabled(data.BrowserPending || data.Port == 0).OnClick(func() { a.send("openBrowser", "") })
			if data.BrowserError != "" {
				ui.Text(data.BrowserError).Style(s.TextColor(s.Palette.Danger), s.FontSize(12))
			}
			if data.Logout {
				ui.Button(label("logout", "Log out")).OnClick(func() { a.settings.Set(false); a.send("logout", "") })
			}
		})
	})
}

func languageName(lang string) string {
	switch lang {
	case "zh-CN":
		return "简体中文"
	case "zh-TW":
		return "繁體中文"
	case "ja":
		return "日本語"
	default:
		return "English"
	}
}
