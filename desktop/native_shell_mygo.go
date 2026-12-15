//go:build slate_desktop && embed_web && slate_mygo && (darwin || linux || windows)

package desktop

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"runtime"
	"strconv"
	"time"

	"slate-kanban/web/icons"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type projectDragID int64

type nativeBoard struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}
type nativeDispatch struct {
	Available bool   `json:"available"`
	Visible   bool   `json:"visible"`
	Enabled   bool   `json:"enabled"`
	Live      bool   `json:"live"`
	CanStart  bool   `json:"canStart"`
	Pending   bool   `json:"pending"`
	Error     string `json:"error"`
}
type nativeSnapshot struct {
	ReviewCount  int               `json:"reviewCount"`
	Sequence     int64             `json:"sequence"`
	Ready        bool              `json:"ready"`
	Route        string            `json:"route"`
	BoardID      int64             `json:"boardId"`
	AgentsSearch string            `json:"agentsSearch"`
	Boards       []nativeBoard     `json:"boards"`
	Theme        string            `json:"theme"`
	CardOpen     bool              `json:"cardOpen"`
	ModalDepth   int               `json:"modalDepth"`
	SettingsOpen bool              `json:"settingsOpen"`
	Update       bool              `json:"update"`
	Labels       map[string]string `json:"labels"`
	Dispatch     nativeDispatch    `json:"dispatch"`
}

func (data nativeSnapshot) modalOpen() bool {
	return data.CardOpen || data.SettingsOpen || data.ModalDepth > 0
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
	if !data.Ready || (data.modalOpen() && kind != "settings") {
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
	nativeBG         = s.LightDark(s.Oklch(.972, .002, 264), s.RGBA(24, 24, 24, 1))
	nativeSidebarBG  = s.LightDark(s.Oklch(.961, .002, 264), s.RGBA(30, 30, 30, 1))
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
	nativeModalShade = s.Of(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0))
)

var nativeIcons = func() map[string]*ui.SVG {
	result := make(map[string]*ui.SVG)
	for _, name := range []string{"chat", "review", "projects", "folder", "agents", "schedules", "settings", "sidebar", "plus", "update"} {
		raw, err := icons.Files.ReadFile(name + ".svg")
		if err != nil {
			panic(err)
		}
		result[name] = ui.MustParseSVG(raw)
	}
	return result
}()

func nativeIcon(name string) {
	size := float32(20)
	if name == "folder" || name == "plus" {
		size = 18
	}
	ui.Icon(nativeIcons[name]).Style(s.Width(size), s.Height(size), s.NoShrink(true))
}

func nativeNavButton(name, title string, selected bool, click func()) ui.Element {
	return nativeNavItem(name, title, selected, click, 0)
}
func nativeNavItem(name, title string, selected bool, click func(), count int) ui.Element {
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
		if count > 0 {
			ui.Box().Style(s.Grow(1))
			ui.Row().Style(s.NoShrink(true), s.MinWidth(20), s.Height(20), s.Padding(0, 6), s.Radius(10), s.Align(s.Center), s.Justify(s.Center), s.Background(s.RGBA(220, 38, 38, 1))).Children(func() {
				ui.Text(strconv.Itoa(count)).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.RGBA(255, 255, 255, 1)))
			})
		}
	})
}

func nativeSmallButton(name, title string, click func()) ui.Element {
	return ui.ButtonBase().Label(title).Tooltip(title).Style(nativeItem, s.Width(32), s.Height(32), s.NoShrink(true), s.Justify(s.Center), s.Padding(5)).OnClick(click).Children(func() { nativeIcon(name) })
}

const nativeSidebarWidth = 224

func (a *nativeShell) view() {
	c := ui.Current()
	// GTK popover theme can become transparent under some compositors. The
	// in-window MyGo menu is still native (not HTML) and stays legible.
	if runtime.GOOS == "linux" {
		c.SetMenuPresentation(ui.PopoverMenus)
	}
	bar := c.TitleBar()
	// One frame clock drives both the title bar seam and WebView position.
	width := ui.AnimateTo(func() float32 {
		if a.sidebar.Get() {
			return nativeSidebarWidth + 1
		}
		return 0
	}, ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseInOut})
	sidebarHidden := func() bool { return width.Get() <= 0 || !a.state.Get().Ready }
	sidebarSize := s.Dynamic(func() s.Attr { return s.Width(width.Get()) })
	ui.Column().Style(nativeFill).Children(func() {
		ui.Row().DragWindow().Style(s.Dynamic(func() s.Attr {
			b := bar.Get()
			height := b.Height
			if height == 0 {
				height = 44
			}
			return s.Of(s.Height(height), s.Padding(0, b.Right+8, 0, b.Left+8), s.Align(s.Center), s.Gap(8), s.Background(nativeBG), s.NoShrink(true))
		})).Children(func() {
			ui.Box().Hidden(sidebarHidden).Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), sidebarSize, s.Background(nativeSidebarBG), s.BorderWidth(0, 1, 0, 0), s.BorderColor(nativeBorder))
			ui.Dynamic(func() {
				data := a.state.Get()
				label := data.text("expand", "Expand sidebar")
				if a.sidebar.Get() {
					label = data.text("collapse", "Collapse sidebar")
				}
				nativeSmallButton("sidebar", label, func() {
					if !a.state.Peek().modalOpen() {
						a.sidebar.Set(!a.sidebar.Peek())
					}
				}).Disabled(data.modalOpen())
			})
			a.modalShade()
		})
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			ui.Column().Hidden(sidebarHidden).Style(sidebarSize, s.NoShrink(true), s.Overflow(s.Clip), s.Background(nativeSidebarBG)).Children(func() {
				ui.Column().Style(s.Position(s.Absolute), s.Right(1), s.Top(0), s.Bottom(0), s.Width(nativeSidebarWidth), s.Background(nativeSidebarBG)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(14, 10, 12, 10), s.Gap(5)).Disabled(func() bool { return a.state.Get().modalOpen() }).Children(func() { ui.Dynamic(func() { a.navigation(a.state.Get()) }) })
				})
				ui.Box().Style(s.Position(s.Absolute), s.Right(0), s.Top(0), s.Bottom(0), s.Width(1), s.Background(nativeBorder))
				// Cover the divider as well as the sidebar, just like the title bar.
				a.modalShade()
			})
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
	// Match the WebView's black/30 overlay, including nested dialogs and the
	// 300ms sheet transition. The title bar and sidebar are outside the DOM.
	shade := ui.AnimateTo(func() float32 {
		data := a.state.Get()
		if !data.SettingsOpen && data.ModalDepth == 0 {
			return 0
		}
		return float32(1 - math.Pow(.7, float64(max(1, data.ModalDepth))))
	}, ui.Animation{Duration: 300 * time.Millisecond, Ease: ui.CubicBezier(.32, .72, 0, 1), NonMotion: true})
	ui.Box().Hidden(func() bool { return shade.Get() == 0 && !a.state.Get().modalOpen() }).Style(nativeModalShade, s.Dynamic(func() s.Attr {
		return s.Background(s.RGBA(0, 0, 0, shade.Get()))
	})).OnClick(func() {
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
	nativeNavItem("review", label("review", "Review"), data.Route == "/review", func() { a.navigate("/review") }, data.ReviewCount)
	ui.Row().Style(s.Align(s.Center), s.Gap(3)).ContextMenu(func(m *ui.Menu) {
		m.Item(label("newSession", "New chat")).OnClick(func() { a.send("newSession", chatPath) })
	}).Children(func() {
		nativeNavButton("projects", label("projects", "Projects"), data.Route == "/", func() { a.navigate("/") }).Style(s.Grow(1), s.NoShrink(false))
		nativeSmallButton("plus", label("newProject", "New project"), func() { a.send("create", "") })
	})
	a.projectList(data, func(source, target int64) {
		a.send("moveProject", fmt.Sprintf("%d:%d", source, target))
	})
	nativeNavButton("agents", label("agents", "Agents"), data.Route == "/agents", func() { a.navigate("/agents" + data.AgentsSearch) })
	nativeNavButton("schedules", label("schedules", "Scheduled tasks"), data.Route == "/schedules", func() { a.navigate("/schedules") })
	ui.Spacer()
	ui.Box().Style(nativeDivider)
	if data.Update {
		nativeNavButton("update", label("checkUpdate", "Check for updates"), false, func() { a.send("showUpdate", "") })
	}
	if d := data.Dispatch; d.Available {
		ui.Row().Style(s.Align(s.Center), s.Padding(6, 10), s.Gap(6)).Children(func() {
			title := label("dispatch", "Agent dispatch")
			ui.Text(title).Style(s.FontSize(14))
			ui.Spacer()
			enabled := ui.NewSignal(d.Enabled)
			ui.Switch(enabled, "").Label(title).Disabled(d.Pending || (!d.Enabled && !d.CanStart)).OnChange(func() {
				a.send("toggleDispatch", strconv.FormatBool(enabled.Peek()))
			})
		})
		if !d.Visible && d.Error != "" {
			ui.Text(d.Error).Style(s.TextColor(s.Palette.Danger), s.FontSize(12))
		}
	}
	nativeNavButton("settings", label("settings", "Settings"), false, func() { a.openSettings("general") })
}

func (a *nativeShell) agentMonitor(data nativeSnapshot) {
	d := data.Dispatch
	label := data.text
	ui.Column().Style(s.NoShrink(true), s.Padding(12, 18), s.Gap(8), s.Background(nativeBG)).Disabled(data.modalOpen()).Children(func() {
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
		})
		if !d.CanStart {
			ui.Text(label("configure", "Configure a local tool and model.")).Style(nativeMuted)
		}
		if d.Error != "" {
			ui.Text(d.Error).Style(s.TextColor(s.Palette.Danger), s.FontSize(12))
		}
	})
	ui.Box().Style(nativeDivider)
}

func (a *nativeShell) projectList(data nativeSnapshot, move func(int64, int64)) {
	label := data.text
	ui.ScrollView().Style(s.MaxHeight(320), s.MinHeight(0), s.Grow(0), s.Padding(0, 0, 0, 8), s.Gap(2)).Children(func() {
		for _, board := range data.Boards {
			path := fmt.Sprintf("/b/%d", board.ID)
			rowStyle := s.Of(s.Align(s.Center), s.Gap(2), s.Radius(9))
			if data.BoardID == board.ID {
				rowStyle = s.Of(rowStyle, s.Background(nativeSelection))
			}
			over := ui.NewSignal(false)
			ui.Row().Style(s.Dynamic(func() s.Attr {
				if over.Get() {
					return s.Of(rowStyle, s.Background(nativeSelection))
				}
				return rowStyle
			})).OnDragOver(func(source projectDragID, active bool) {
				over.Set(active && int64(source) != board.ID)
			}).OnDrop(func(source projectDragID, _ ui.Point) {
				if int64(source) != board.ID {
					move(int64(source), board.ID)
				}
			}).ContextMenu(func(m *ui.Menu) {
				m.Item(label("newSession", "New chat")).OnClick(func() { a.send("newSession", fmt.Sprintf("/chat?board=%d", board.ID)) })
				m.Item(label("projectSettings", "Project settings")).OnClick(func() { a.navigate(path + "/settings") })
			}).Children(func() {
				nativeNavButton("folder", board.Name, data.BoardID == board.ID, func() { a.navigate(path) }).Drag(projectDragID(board.ID)).Style(s.Grow(1), s.NoShrink(false))
				if data.BoardID == board.ID {
					nativeSmallButton("settings", label("projectSettings", "Project settings"), func() { a.navigate(path + "/settings") })
				}
			})
		}
	})
}
