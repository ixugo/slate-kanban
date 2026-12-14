//go:build slate_desktop && embed_web && slate_mygo && (darwin || linux || windows)

package desktop

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"slate-kanban/internal/app"
	"slate-kanban/internal/conf"
)

const displayName = "Slate"

//go:embed icon.png
var appIcon []byte

//go:embed tray.png
var trayIcon []byte

// Run keeps Slate's independent HTTP/MCP service and replaces only the native
// window host. The existing configuration lock also prevents overlap with Wails.
func Run(build app.BuildInfo) (string, error) {
	mygo.App.SetName(displayName)
	mygo.App.SetVersion(build.Version)
	if dir, err := conf.DefaultDir(); err == nil {
		// Separate the WebView profile from Wails; keep the database and config
		// in their original location so no application data migration is needed.
		mygo.App.SetPath(mygo.PathUserData, filepath.Join(dir, "webview-mygo"))
		mygo.App.SetPath(mygo.PathCache, filepath.Join(dir, "webview-mygo-cache"))
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return "", nil
	}
	var window *mygo.Window
	var page *mygo.Page
	var shell *nativeShell
	if os.Getenv("SLATE_DESKTOP_WEB_ONLY") != "1" {
		shell = newNativeShell()
		mygo.Bind(&NativeShellBridge{shell: shell})
	}
	show := func() {
		if window == nil {
			return
		}
		if window.IsMinimized() {
			window.Restore()
		}
		if runtime.GOOS == "darwin" {
			mygo.App.Show()
		}
		window.Show()
		window.Focus()
	}
	mygo.App.OnSecondInstance(func([]string, string) { show() })
	cfg, closeConfig, cfgErr := loadConfig(build.Version)
	if closeConfig != nil {
		defer closeConfig()
	}
	language := newDesktopLanguage(cfg.Runtime.ConfigDir)
	if cfgErr != nil {
		return "", showMyGoStartupError(cfgErr, language.text())
	}
	if runtime.GOOS == "darwin" {
		cfg.Runtime.InstallDesktopUpdate = func(ctx context.Context, path string) error {
			if err := prepareMacUpdate(ctx, path); err != nil {
				return err
			}
			time.AfterFunc(time.Second, mygo.App.Quit)
			return nil
		}
	}
	restart := make(chan string, 1)
	cfg.Runtime.RequestRestart = func(exe string) bool {
		select {
		case restart <- exe:
		default:
		}
		return true
	}
	s, err := startService(cfg, build, language, openDesktopBrowser)
	if err != nil {
		return "", showMyGoStartupError(err, language.text())
	}
	// Do not intercept an application quit as a window close. Otherwise macOS
	// would keep running when the user chooses Quit or installs an update.
	quitting := false
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { quitting = true })
	mygo.App.OnQuitCanceled(func() { quitting = false })
	mygo.App.OnQuit(func() {
		if err := s.close(); err != nil {
			slog.Error("关闭 Slate 服务失败", "err", err)
		}
		closeConfig()
	})
	done := make(chan struct{})
	restartPath := make(chan string, 1)
	var tray *mygo.Tray
	mygo.App.WhenReady(func() {
		opts := mygo.WindowOptions{
			Title: displayName, URL: s.url, Width: 1280, Height: 820, MinWidth: 760, MinHeight: 520,
			Page: mygo.PageOptions{PreloadScript: mygoPreload(s, language), TrustedOrigins: []string{s.url}},
		}
		if runtime.GOOS == "darwin" {
			opts.TitleBarStyle = mygo.TitleBarHiddenInset
			// MyGo reports the symmetric inset height for our centered sidebar button.
			opts.TrafficLightPosition = &mygo.Point{X: 16, Y: 19}
			opts.Page.UserAgentSuffix = "SlateDesktop"
		}
		if shell != nil {
			opts.Content = ui.View(shell.view)
			window = mygo.NewWindow(opts)
			shell.window = window
			viewOpts := mygo.WebViewOptions{URL: s.url, Page: opts.Page}
			viewOpts.Page.PreloadScript = fmt.Sprintf("if (location.origin === %q && window.top === window) window.slateNativeShell = true;\n", s.url) + viewOpts.Page.PreloadScript
			view, createErr := window.NewWebView(viewOpts)
			if createErr != nil {
				slog.Error("MyGo embedded WebView", "err", createErr)
				// Fail closed rather than leaving a blank native frame.
				go mygo.App.Quit()
				return
			}
			page = view.Page()
			shell.web.Set(view)
		} else {
			window = mygo.NewWindow(opts)
			page = window.Page()
		}
		_ = window.SetIcon(appIcon)
		// Only Slate's own origin can remain inside the main privileged page.
		if shell != nil {
			page.OnPageTitleUpdated(func(e *mygo.TitleEvent) { window.SetTitle(e.Title) })
		}
		page.OnWillNavigate(func(e *mygo.NavigateEvent) {
			u, err := url.Parse(e.URL)
			if err == nil && u.Scheme+"://"+u.Host == s.url {
				if shell != nil {
					shell.reset()
				}
				return
			}
			e.PreventDefault()
			if err == nil && e.UserInitiated && (u.Scheme == "http" || u.Scheme == "https") {
				go func() { _ = mygo.Shell.OpenExternal(e.URL) }()
			}
		})
		if runtime.GOOS == "darwin" {
			window.OnClose(func(event *mygo.CloseEvent) {
				if !quitting {
					event.PreventDefault()
					window.Hide()
				}
			})
			mygo.App.OnActivate(func(visible bool) {
				if !visible {
					show()
				}
			})
			tray, err = newMyGoTray(s, page, show, language)
			if err != nil {
				slog.Warn("创建 Slate 托盘失败", "err", err)
			}
		}
		openSettings := func(tab string) {
			show()
			if shell != nil {
				shell.openSettings(tab)
			} else if s.menu != nil {
				s.menu.open(tab)
			} else {
				go func() { _, _ = page.Eval(fmt.Sprintf("document.documentElement.dataset.slateSettingsTab = %q", tab)) }()
			}
		}
		updateMenu := func() { mygo.App.SetMenu(mygoApplicationMenu(page, s.url, show, openSettings, language.text())) }
		updateMenu()
		go func() {
			for {
				select {
				case exe := <-restart:
					restartPath <- exe
					mygo.App.Quit()
					return
				case <-s.done:
					mygo.App.Quit()
					return
				case <-language.changed:
					updateMenu() // MyGo marshals menu operations to the UI thread.
				case <-done:
					return
				}
			}
		}()
	})
	runErr := mygo.App.Run()
	close(done)
	// Keep the tray alive as long as the event loop; MyGo owns its lifetime.
	runtime.KeepAlive(tray)
	var exe string
	select {
	case exe = <-restartPath:
	default:
	}
	return exe, errors.Join(runErr, s.close())
}

// MyGo's preload runs before the document exists. Publish the capability
// paths immediately, but wait for DOM-dependent bridges before installing them.
func mygoPreload(s *service, language *desktopLanguage) string {
	globals := s.cleanup.script(s.url) + ";\n" + s.dispatch.script(s.url) + ";\n" + s.connection.script(s.url) + ";\n" + s.chat.script(s.url)
	dom := language.script(s.url)
	if s.menu != nil {
		dom += ";\n" + s.menu.script(s.url)
	}
	return globals + fmt.Sprintf(`;(() => {
		if (location.origin !== %q || window.top !== window) return;
		const setup = () => {
			document.documentElement.dataset.slateMygo = '';
			%s
		};
		if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', setup, {once:true});
		else setup();
	})();`, s.url, dom) + s.benchmarkScript()
}

func showMyGoStartupError(err error, text desktopText) error {
	mygo.App.WhenReady(func() {
		go func() {
			_, _ = mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageError, Title: displayName, Message: text.startupMessage(err), Buttons: []string{text.confirm}})
			mygo.App.Quit()
		}()
	})
	return errors.Join(err, mygo.App.Run())
}

func mygoAction(label string, fn func()) *mygo.MenuItem {
	return &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) { fn() }}
}
func mygoRole(label string, role mygo.MenuRole) *mygo.MenuItem {
	return &mygo.MenuItem{Label: label, Role: role}
}
func mygoSeparator() *mygo.MenuItem { return &mygo.MenuItem{Type: mygo.MenuItemSeparator} }

func mygoApplicationMenu(page *mygo.Page, origin string, show func(), openSettings func(string), text desktopText) *mygo.Menu {
	var items []*mygo.MenuItem
	if runtime.GOOS == "darwin" {
		settings := mygoAction(text.settings, func() { openSettings("general") })
		settings.Accelerator = "Cmd+,"
		items = append(items, &mygo.MenuItem{Label: displayName, Submenu: []*mygo.MenuItem{
			mygoAction(text.about, func() { openSettings("about") }), settings, mygoSeparator(),
			mygoRole(text.hide, mygo.RoleHide), mygoRole(text.hideOthers, mygo.RoleHideOthers), mygoRole(text.showAll, mygo.RoleUnhide),
			mygoSeparator(), mygoRole(text.quit, mygo.RoleQuit),
		}})
	} else {
		items = append(items, &mygo.MenuItem{Label: text.navigate, Submenu: []*mygo.MenuItem{
			mygoAction(text.show, show),
			mygoAction(text.boards, func() { _ = page.LoadURL(origin); show() }),
			mygoAction(text.agents, func() { _ = page.LoadURL(origin + "/agents"); show() }),
			mygoAction(text.settings, func() { openSettings("general") }),
			mygoAction(text.about, func() { openSettings("about") }),
			mygoSeparator(), mygoAction(text.quit, mygo.App.Quit),
		}})
	}
	items = append(items, &mygo.MenuItem{Label: text.edit, Submenu: []*mygo.MenuItem{
		mygoRole(text.undo, mygo.RoleUndo), mygoRole(text.redo, mygo.RoleRedo), mygoSeparator(),
		mygoRole(text.cut, mygo.RoleCut), mygoRole(text.copy, mygo.RoleCopy), mygoRole(text.paste, mygo.RolePaste), mygoRole(text.selectAll, mygo.RoleSelectAll),
	}})
	if runtime.GOOS == "darwin" {
		items = append(items, &mygo.MenuItem{Label: text.window, Submenu: []*mygo.MenuItem{mygoRole(text.minimise, mygo.RoleMinimize)}})
	}
	return mygo.NewMenu(items)
}

func newMyGoTray(s *service, page *mygo.Page, show func(), language *desktopLanguage) (*mygo.Tray, error) {
	tray, err := mygo.NewTray(mygo.TrayOptions{ID: "slate-recent", Icon: trayIcon, IconIsTemplate: true, ToolTip: displayName})
	if err != nil {
		return nil, err
	}
	openMenu := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cards, err := s.recentCards(ctx, 8)
		text := language.text()
		var items []*mygo.MenuItem
		switch {
		case err != nil:
			items = append(items, &mygo.MenuItem{Label: text.unavailable, Disabled: true})
		case len(cards) == 0:
			items = append(items, &mygo.MenuItem{Label: text.empty, Disabled: true})
		default:
			for _, card := range cards {
				items = append(items, mygoAction(card.Key+"  "+card.Title, func() {
					_ = page.LoadURL(fmt.Sprintf("%s/b/%d?card=%d", s.url, card.BoardID, card.ID))
					show()
				}))
			}
		}
		items = append(items, mygoSeparator(), mygoAction(text.quit, mygo.App.Quit))
		tray.SetMenu(mygo.NewMenu(items))
		tray.PopUpMenu()
	}
	tray.OnClick(openMenu)
	tray.OnRightClick(openMenu)
	return tray, nil
}
