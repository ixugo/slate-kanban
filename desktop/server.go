package desktop

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"slate-kanban/internal/app"
	"slate-kanban/internal/conf"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/lifecycle"
	"slate-kanban/internal/web/mcpapi"
)

type service struct {
	url         string
	connection  desktopConnection
	recentCards func(context.Context, int) ([]kanban.RecentCard, error)
	dispatch    *desktopDispatch
	menu        *desktopMenuBridge
	chat        *chatBridge
	close       func() error
	done        <-chan struct{}
	cleanup     worktreeCleanup
	benchmark   desktopBenchmark
}

func loadConfig(version string) (conf.Bootstrap, func(), error) {
	dir, err := conf.DefaultDir()
	if err != nil {
		return conf.Bootstrap{}, nil, err
	}
	bc, closeConfig, err := app.OpenConfig(dir)
	bc.Runtime.ConfigDir = dir
	bc.Runtime.BuildVersion = version
	bc.Runtime.Desktop = true
	return bc, closeConfig, err
}

func startService(bc conf.Bootstrap, build app.BuildInfo, language *desktopLanguage, openURL func(context.Context, string) error) (*service, error) {
	// Keep the private WebView origin stable regardless of network sharing.
	bc.Server.HTTP.Host = "127.0.0.1"
	host, port := "0.0.0.0", bc.Server.HTTP.Port
	// On macOS a wildcard socket can coexist with an existing listener
	// on 127.0.0.1. The WebView would then connect to the other process.
	if runtime.GOOS == "darwin" && port > 0 {
		probe, err := net.Listen("tcp4", net.JoinHostPort(bc.Server.HTTP.Host, strconv.Itoa(port)))
		if errors.Is(err, errAddressInUse) {
			port = 0
		} else if err != nil {
			return nil, fmt.Errorf("Slate 无法检查本机端口: %w", err)
		} else if err := probe.Close(); err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if port != 0 && errors.Is(err, errAddressInUse) {
		listener, err = net.Listen("tcp4", net.JoinHostPort(host, "0"))
	}
	if err != nil {
		return nil, fmt.Errorf("Slate 无法监听本机服务: %w", err)
	}
	bc.Server.HTTP.Port = listener.Addr().(*net.TCPAddr).Port

	log, closeLog := app.SetupLog(&bc)
	build.Register()
	fresh := language != nil && newDesktopDatabase(bc)
	services, cleanup, err := app.WireApp(&bc, log)
	if err != nil {
		closeLog()
		return nil, errors.Join(err, listener.Close())
	}

	closing, cancel := context.WithCancel(context.Background())
	origin := strings.TrimSuffix(strings.ToLower(app.DisplayURL(&bc)), ":80")
	handler := lifecycle.Wrap(services.Handler, closing)
	publicHandler := handler
	access := newNetworkAccess(bc.Runtime.ConfigDir)
	connection := desktopConnection{port: bc.Server.HTTP.Port, accessPath: "/.slate-desktop/" + rand.Text() + "/network"}
	if openURL != nil {
		connection.openPath = "/.slate-desktop/" + rand.Text() + "/browser"
		handler = connection.wrap(origin, openURL, handler)
	}
	localCleanup := newWorktreeCleanup()
	var dispatch *desktopDispatch
	var cleanupDone <-chan struct{}
	var menu *desktopMenuBridge
	var chat *chatBridge
	if language != nil {
		handler = language.wrap(origin, handler)
		connection.graphPath = "/.slate-desktop/" + rand.Text() + "/git-graph"
		handler = wrapGitGraph(origin, connection.graphPath, services.Kanban.GetBoard, handler)
		handler = wrapCleanup(origin, localCleanup.path, runWorktreeCleanup(services.Kanban), handler)
		dispatch = newDesktopDispatch(services.Kanban, bc.Runtime.ConfigDir, language.text)
		if fresh {
			ids, seedErr := services.Kanban.SeedDesktopRoster(closing)
			if seedErr == nil && len(ids) == 2 {
				cfg := dispatch.config
				cfg.Setup = &setupProgress{Step: 1, IDs: ids}
				seedErr = dispatch.applyConfig(cfg)
			}
			if seedErr != nil {
				dispatch.close()
				cancel()
				cleanup()
				closeLog()
				return nil, errors.Join(seedErr, listener.Close())
			}
		}
		cleanupDone = startWorktreeCleanupReconciler(closing, services.Kanban)
		handler = dispatch.wrap(origin, handler)
		handler = mcpapi.WithLocalTools(handler, localAgentTools(services.Kanban, &dispatch.transcripts, dispatch))
		chat = newChatBridge(closing, bc.Runtime.ConfigDir, services.Kanban)
		if err := services.DB.AutoMigrate(&desktopChatPreference{}); err != nil {
			slog.Error("Chat preferences unavailable", "err", err)
		} else {
			chat.db = services.DB
		}
		chat.metrics = &dispatch.transcripts
		chat.createTask = services.Kanban.CreateCard
		handler = chat.wrap(origin, handler)
		if runtime.GOOS == "darwin" {
			menu = newDesktopMenuBridge()
			handler = menu.wrap(closing, origin, func(ctx context.Context) error {
				return exec.CommandContext(ctx, "/usr/bin/open", "https://github.com/ixugo/slate-kanban").Run()
			}, handler)
		}
	}
	benchmark, handler := newDesktopBenchmark(origin, handler)
	httpServer := &http.Server{
		Handler:           access.wrap(origin, connection.accessPath, handler, publicHandler),
		ReadTimeout:       bc.Server.HTTP.Timeout.Duration(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	done := make(chan struct{})
	var serveErr error
	go func() {
		defer close(done)
		if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
	}()

	closeService := sync.OnceValue(func() error {
		cancel()
		if dispatch != nil {
			dispatch.close()
		}
		// A speculative browser connection can be in StateNew until the
		// five-second header timeout. Give graceful shutdown a margin beyond
		// that timeout instead of intermittently treating a normal close as failure.
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		err := httpServer.Shutdown(ctx)
		if err != nil {
			err = errors.Join(err, httpServer.Close())
		}
		<-done
		if cleanupDone != nil {
			<-cleanupDone
		}
		cleanup()
		closeLog()
		return errors.Join(serveErr, err)
	})

	return &service{
		url:         origin,
		connection:  connection,
		recentCards: services.Kanban.RecentCards,
		dispatch:    dispatch,
		menu:        menu,
		chat:        chat,
		close:       closeService,
		done:        done,
		cleanup:     localCleanup,
		benchmark:   benchmark,
	}, nil
}
