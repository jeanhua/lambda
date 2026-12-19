// Command lambda-gui is the Wails v3 desktop frontend of Lambda. It shares the
// entire application core with the CLI; the webview only renders static HTML,
// CSS and ES modules embedded into the binary.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/jeanhua/lambda/frontend"
	"github.com/jeanhua/lambda/internal/app"
	"github.com/jeanhua/lambda/internal/update"
)

const (
	initialUpdateDelay = 1500 * time.Millisecond
	updateCheckEvery   = 6 * time.Hour
)

// Build metadata injected via -ldflags "-X main.version=... -X main.commit=...
// -X main.buildDate=...".
var (
	version   = "dev"
	commit    = ""
	buildDate = ""
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Lambda 启动失败:", err)
		os.Exit(1)
	}
}

func run() error {
	core, err := app.New(app.Options{
		Version:   version,
		Commit:    commit,
		BuildDate: buildDate,
	})
	if err != nil {
		return err
	}

	// Keep the dependency/storage statistics warm in the background while the
	// desktop app is running. The goroutine stops when the app exits.
	bgCtx, stopBackground := context.WithCancel(context.Background())
	defer stopBackground()
	go core.Engine.StartDepsAutoRefresh(bgCtx)

	updater := update.New(update.Options{
		CurrentVersion: core.Version,
		Args:           os.Args[1:],
		GOOS:           core.Runtime.GOOS,
		GOARCH:         core.Runtime.GOARCH,
		Client:         core.Runtime.HTTP,
		DownloadsDir:   filepath.Join(core.Paths.DownloadsDir, "updates"),
		Now:            core.Runtime.Now,
	})
	// Remove the backup and staging files left by a previous self-update.
	updater.CleanupOld()

	svc := newService(core, updater)
	go autoCheckAppUpdates(bgCtx, svc)
	wailsApp := application.New(application.Options{
		Name:        app.Name,
		Description: "模块化工具链管理器：检测、安装、配置与依赖清理",
		Services:    []application.Service{application.NewService(svc)},
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(frontend.FS()),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		ErrorHandler: func(err error) {
			fmt.Fprintln(os.Stderr, "Lambda 运行时错误:", err)
		},
	})
	svc.attach(wailsApp)

	wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "Lambda — 工具链管理器",
		Width:            1320,
		Height:           860,
		MinWidth:         1024,
		MinHeight:        680,
		BackgroundColour: application.NewRGB(14, 15, 18),
		URL:              "/",
		// The system title bar is replaced by the themed topbar in index.html
		// (drag regions + caption buttons). On Windows, native non-client
		// hit testing keeps dragging, double-click maximize and Snap layouts.
		Frameless: true,
		Windows: application.WindowsWindow{
			NonClientRegionSupport: true,
		},
	})

	return wailsApp.Run()
}

// autoCheckAppUpdates periodically checks GitHub Releases for a newer app
// version and broadcasts the result to the UI via "lambda:update". Network
// failures are logged and ignored; the next tick retries.
func autoCheckAppUpdates(ctx context.Context, svc *Service) {
	wait := initialUpdateDelay
	for {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		checkCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		_, err := svc.CheckAppUpdate(checkCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "检查应用更新失败:", err)
		}
		wait = updateCheckEvery
	}
}
