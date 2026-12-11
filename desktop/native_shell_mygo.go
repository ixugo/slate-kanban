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
	Sequence     int64             `json:"sequence"`
	Ready        bool              `json:"ready"`
	Route        string            `json:"route"`
	BoardID      int64             `json:"boardId"`
	AgentsSearch string            `json:"agentsSearch"`
	Boards       []nativeBoard     `json:"boards"`
	Theme        string            `json:"theme"`
	SettingsOpen bool              `json:"settingsOpen"`
	Update       bool              `json:"update"`
	Labels       map[string]string `json:"labels"`
	Dispatch     nativeDispatch    `json:"dispatch"`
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
}

func newNativeShell() *nativeShell {
	return &nativeShell{
		web:     ui.NewSignal[*mygo.WebView](nil),
		state:   ui.NewSignalFunc(nativeSnapshot{}, func(a, b nativeSnapshot) bool { return reflect.DeepEqual(a, b) }),
		sidebar: ui.NewSignal(true),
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
			a.state.Set(nativeSnapshot{})
			return
		}
		a.state.Set(next)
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
	})
}

func (a *nativeShell) send(kind, value string) {
	data := a.state.Peek()
	if !data.Ready || (data.SettingsOpen && kind != "settings") {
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
	if tab != "general" && tab != "about" {
		return
	}
	if view := a.web.Peek(); view != nil {
		view.Focus()
	}
	a.send("settings", tab)
}

// Keep the native chrome in the same neutral palette as the React app.
// The colors follow the current app theme (including manual light/dark).
var (
	nativeBG         = s.LightDark(s.Oklch(.972, .002, 264), s.Oklch(.165, .004, 270))
	nativeSidebarBG  = s.LightDark(s.Oklch(.961, .002, 264), s.Oklch(.216, .004, 270))
	nativeText       = s.LightDark(s.Oklch(.225, .004, 270), s.Oklch(.965, .003, 90))
	nativeSecondary  = s.LightDark(s.Oklch(.50, .006, 264), s.Oklch(.72, .01, 270))
	nativeSelection  = s.LightDark(s.Oklch(.925, .004, 264), s.Oklch(.30, .006, 270))
	nativeHover      = s.LightDark(s.Oklch(.94, .003, 264), s.Oklch(.265, .006, 270))
	nativeBorder     = s.LightDark(s.RGBA(0, 0, 0, .09), s.RGBA(255, 255, 255, .10))
	nativeFocus      = s.LightDark(s.Oklch(.574, .19, 256), s.Oklch(.7, .16, 256))
	nativeFill       = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch))
	nativeMuted      = s.Of(s.TextColor(s.Palette.TextMuted), s.FontSize(12))
	nativeItem       = s.Of(s.Height(36), s.Padding(0, 10), s.Gap(10), s.Radius(9), s.Justify(s.Start), s.Align(s.Center), s.BorderWidth(0), s.TextColor(nativeText), s.Background(s.Transparent), s.Hover(s.Background(nativeHover)), s.Pressed(s.Background(nativeSelection)), s.FocusVisible(s.BorderColor(nativeFocus), s.BorderWidth(1)))
	nativeSelected   = s.Of(nativeItem, s.Background(nativeSelection), s.Hover(s.Background(nativeSelection)))
	nativeDivider    = s.Of(s.Height(1), s.Background(nativeBorder), s.NoShrink(true))
	nativeModalShade = s.Of(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0), s.Background(s.RGBA(0, 0, 0, .30)))
)

func iconPath(path string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">` + path + `</svg>`))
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
	weight := s.Medium
	fontSize := float32(13.5)
	if selected {
		style = nativeSelected
	}
	if name == "folder" {
		style = s.Of(style, s.Height(32), s.Padding(0, 4, 0, 8), s.Gap(8))
		fontSize = 13
		if !selected {
			style = s.Of(style, s.TextColor(nativeSecondary))
			weight = s.Regular
		}
	}
	button := ui.ButtonBase().Label(title).Style(style, s.MinWidth(0), s.NoShrink(true)).OnClick(click)
	if name == "folder" {
		button.Tooltip(title)
	}
	return button.Children(func() {
		nativeIcon(name)
		ui.Text(title).Style(s.SingleLine(true), s.FontSize(fontSize), s.FontWeight(weight))
	})
}

func nativeSmallButton(name, title string, click func()) ui.Element {
	return ui.ButtonBase().Label(title).Tooltip(title).Style(nativeItem, s.Width(32), s.Height(32), s.NoShrink(true), s.Justify(s.Center), s.Padding(5)).OnClick(click).Children(func() { nativeIcon(name) })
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
			return s.Of(s.Height(max(float32(44), b.Height)), s.Padding(0, right, 0, left), s.Align(s.Center), s.Gap(8), s.Background(nativeBG), s.NoShrink(true))
		})).Children(func() {
			ui.Dynamic(func() {
				data := a.state.Get()
				label := data.text("expand", "Expand sidebar")
				if a.sidebar.Get() {
					label = data.text("collapse", "Collapse sidebar")
				}
				nativeSmallButton("sidebar", label, func() {
					if !a.state.Peek().SettingsOpen {
						a.sidebar.Set(!a.sidebar.Peek())
					}
				}).Disabled(data.SettingsOpen)
			})
			a.modalShade()
		})
		ui.Box().Style(nativeDivider)
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			ui.Column().Hidden(func() bool { return !a.sidebar.Get() || !a.state.Get().Ready }).Style(s.Width(224), s.NoShrink(true), s.Background(nativeSidebarBG)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(14, 10, 12, 10), s.Gap(5)).Disabled(func() bool { return a.state.Get().SettingsOpen }).Children(func() { ui.Dynamic(func() { a.navigation(a.state.Get()) }) })
				a.modalShade()
			})
			ui.Box().Hidden(func() bool { return !a.sidebar.Get() || !a.state.Get().Ready }).Style(s.Width(1), s.Background(nativeBorder), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				ui.Dynamic(func() {
					data := a.state.Get()
					if data.Ready && data.Dispatch.Visible {
						ui.Column().Style(s.NoShrink(true)).Children(func() {
							a.agentMonitor(data)
							a.modalShade()
						})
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
}

// The React modal lives in the embedded WebView. Dim the native regions
// alongside it and keep their controls inert without covering the WebView.
func (a *nativeShell) modalShade() {
	ui.Box().Hidden(func() bool { return !a.state.Get().SettingsOpen }).Style(nativeModalShade).OnClick(func() {
		if view := a.web.Peek(); view != nil {
			view.Focus()
		}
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
			rowStyle := s.Of(s.Align(s.Center), s.Gap(2), s.Radius(9))
			if data.BoardID == board.ID {
				rowStyle = s.Of(rowStyle, s.Background(nativeSelection))
			}
			ui.Row().Style(rowStyle).ContextMenu(func(m *ui.Menu) {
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
	ui.Column().Style(s.NoShrink(true), s.Padding(12, 18), s.Gap(8), s.Background(s.Palette.Surface)).Disabled(data.SettingsOpen).Children(func() {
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
