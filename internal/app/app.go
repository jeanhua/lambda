// Package app wires the shared engine, platform services and all built-in
// toolchain providers together for both the CLI and the desktop application.
package app

import (
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/engine"
	"github.com/jeanhua/lambda/internal/platform"
	"github.com/jeanhua/lambda/internal/providers/all"
	"github.com/jeanhua/lambda/internal/store"
)

const (
	// Name is the product name.
	Name = "Lambda"
	// Identifier is the application identifier used by the desktop app.
	Identifier = "cn.jeanhua.lambda"
)

// Options configures application wiring. Zero values select production
// defaults; tests inject paths, executors, HTTP clients and env appliers.
type Options struct {
	Version    string
	Commit     string
	BuildDate  string
	Paths      *core.Paths
	Exec       core.Executor
	HTTP       *http.Client
	EnvApplier platform.EnvApplier
	Registry   *core.Registry
}

// App owns the long-lived services shared by all frontends.
type App struct {
	Engine    *engine.Engine
	Runtime   *core.Runtime
	Store     *store.Store
	Registry  *core.Registry
	Paths     core.Paths
	Version   string
	Commit    string
	BuildDate string
}

// DefaultHTTPClient returns an HTTP client with no whole-request deadline
// (large toolchain downloads may take minutes) but with transport timeouts.
// Proxy settings follow proxy environment variables first and fall back to
// the operating system's system proxy configuration.
func DefaultHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = platform.HTTPProxyFunc()
	transport.ResponseHeaderTimeout = 40 * time.Second
	transport.TLSHandshakeTimeout = 15 * time.Second
	transport.IdleConnTimeout = 60 * time.Second
	return &http.Client{Transport: transport}
}

// New builds the application graph.
func New(opts Options) (*App, error) {
	var paths core.Paths
	if opts.Paths != nil {
		paths = *opts.Paths
	} else {
		p, err := platform.ResolvePaths()
		if err != nil {
			return nil, fmt.Errorf("解析 Lambda 数据目录失败: %w", err)
		}
		paths = p
	}
	if err := platform.EnsureBaseDirs(paths); err != nil {
		return nil, fmt.Errorf("创建 Lambda 数据目录失败: %w", err)
	}
	st, err := store.Open(paths.StateFile)
	if err != nil {
		return nil, err
	}
	exec := opts.Exec
	if exec == nil {
		exec = platform.RealExecutor{}
	}
	client := opts.HTTP
	if client == nil {
		client = DefaultHTTPClient()
	}
	rt := core.NewRuntime(paths, exec, client, opts.Version)
	snaps := store.NewSnapshotStore(filepath.Join(paths.SnapshotsDir, "config"))
	reg := opts.Registry
	if reg == nil {
		reg = core.NewRegistry()
		if err := all.Register(reg); err != nil {
			return nil, err
		}
	}
	eng := engine.New(reg, st, rt, snaps, opts.EnvApplier)
	return &App{
		Engine:    eng,
		Runtime:   rt,
		Store:     st,
		Registry:  reg,
		Paths:     paths,
		Version:   valueOr(opts.Version, "dev"),
		Commit:    opts.Commit,
		BuildDate: opts.BuildDate,
	}, nil
}

func valueOr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

// Info returns application and host metadata for the About page and CLI.
func (a *App) Info() domain.AppInfo {
	return domain.AppInfo{
		Name:       Name,
		Version:    a.Version,
		Commit:     a.Commit,
		BuildDate:  a.BuildDate,
		Identifier: Identifier,
		GoVersion:  runtime.Version(),
		OS:         a.Runtime.GOOS,
		Arch:       a.Runtime.GOARCH,
		Paths:      a.Paths.AppPaths(),
	}
}
