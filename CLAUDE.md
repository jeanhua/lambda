# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

Go 1.27+ (see `go.mod`). On Windows run `make` from Git Bash / MSYS2, or invoke the equivalent `go` command directly. `GOPROXY=https://goproxy.cn,direct` is recommended in mainland China.

```bash
make fmt          # gofmt -w cmd internal frontend
make fmt-check    # CI format check
make vet          # go vet ./...
make test         # go test ./...
make test-js      # node --test "frontend/tests/*.test.js" (Node 22+, optional, not needed to build)
make verify       # fmt-check + vet + test
make build-cli VERSION=0.1.0     # build/bin/lambda
make build-gui VERSION=0.1.0     # build/bin/lambda-gui (Wails v3, production tags)
make run-cli ARGS='scan'
make run-gui
make bindings     # regenerate Wails JS bindings into frontend/dist/bindings (needs wails3 CLI)
make icons        # sync all derived icons from icon/lambda-256.png and regenerate syso (needs Pillow + wails3)
make syso         # regenerate cmd/lambda-gui/wails_windows_*.syso (needs wails3 CLI)
```

Single test: `go test ./internal/engine -run TestName` or `go test ./internal/providers/golang -run TestName -v`.
Single JS test: `node --test frontend/tests/format.test.js`.

Build version metadata is injected via `-ldflags "-X main.version=... -X main.commit=... -X main.buildDate=..."` (`main` package vars in `cmd/lambda`, `cmd/lambda-gui`). Linux GUI builds default to `-tags "production,purego,gtk3"` with `CGO_ENABLED=0`; Windows adds `-H windowsgui` and embeds the checked-in `.syso` resources.

## Architecture

Lambda is a local toolchain manager sharing one Go core between a Cobra CLI (`cmd/lambda`) and a Wails v3 desktop app (`cmd/lambda-gui` + `frontend/`). All business logic lives under `internal/`; the two frontends only parse args, render, and call `internal/app`.

```text
cmd/lambda (CLI)  ─┐
cmd/lambda-gui  ───┼─ internal/app (wires Paths, Store, Runtime, Registry, Engine)
                   └─ internal/engine (orchestration)
                        └─ internal/core (Provider SPI, Registry, Runtime)
                             └─ internal/providers/* registered in internal/providers/all
```

- `internal/app/app.go`: single assembly point (`app.New`); CLI and GUI share it. Tests inject fake `core.Executor`, HTTP client, `platform.EnvApplier`, paths.
- `internal/core`: `Provider` SPI + optional capability interfaces (`VersionLister`, `Installer`, `ConfigSource`, `StorageSource`, `PackageManager`, `Diagnoser`). Capabilities are derived from which interfaces a provider implements — do not implement empty stubs. `Runtime` carries paths, executor, HTTP client, env lookup (`Getenv` resolves overrides > active installation env > process env), download locks, clock.
- `internal/providers/{golang,rust,node,java,cpp,buildtools,gittools}`: one package per domain; `internal/providers/all` is the only registration point. `Info().Category`/`Ecosystem` drive frontend sidebar grouping.
- `internal/engine`: detection (`Scan`), plan lifecycle, activation, config, deps/storage cleanup, quarantine, cache relocation, doctor, tasks.
- `internal/planner`: `Plan` (serializable metadata + in-memory `Apply` closure) and `Reporter`. Plan IDs live in engine memory only (bounded to last 100) and are invalid after restart.
- Supporting packages: `domain` (all serializable DTOs), `config` (Target abstraction, presets, INI/YAML/TOML/XML/Gradle/go-env editors, HTTP test), `fetch` (size-limited HTTP, SHA-256/512 verification, safe archive extraction), `fsutil` (atomic write, safe delete, copy, measure), `platform` (paths via `LAMBDA_HOME`/`LAMBDA_USER_HOME`, exec with Windows `.cmd` handling, proxy discovery, user env modification via registry on Windows / shell rc blocks on Unix), `store` (`state.json`, config snapshots).

### Core operational model

- **Plan → Preview → Apply → Verify**: every mutation goes through `Engine.PlanXxx` returning a serializable `domain.Plan` while keeping the executable `*planner.Plan` in memory. `Apply` (async, returns `domain.Task`) or `ApplyAndWait` (CLI) runs it; tasks persist under `<DataDir>/tasks/`, emit `TaskEvent`s, and support cancellation via context.
- **Strict read-only detection/planning**: `Detect`, `Scan`, `DepsScan`, `Doctor`, and all `Plan*` methods must not download or write. Actual downloads/extractions/writes happen inside `Plan.Apply` closures, using staged temp dirs + atomic rename + cleanup on failure.
- **Manual plans**: `planner.ManualPlan` marks `Manual=true`; `Engine.Apply` refuses to execute it (`ErrManualAction`). CLI prints commands with exit code 0; GUI shows read-only steps. Use for actions needing system package managers or elevation — never auto-elevate or touch system-level config.
- **Activation** (`engine/activation.go`) is provider-agnostic: derives PATH prepends and env vars from `state.Selections` + each installation's `Activation{PathDirs, Env}`, backs up before modifying, uses `platform.EnvApplier`. Uninstalling the active installation is rejected.
- **Config** uses `config.Target` (`Info` schema + presets, `Read`, `PlanWrite`, `Test`). `PlanWrite` must reject no-op changes with an error containing `没有变化` (import logic relies on it), preserve comments/unknown fields, snapshot before writing, and read back to verify. Sensitive fields are masked in state/export unless explicitly requested.
- **Destructive operations** (permanent cleanup, purge, uninstall) must set `domain.Plan.Destructive = true`; quarantine is the default for cleanup and paths are validated against protected directories (home, data, config, managed, cache).
- User data lives in per-platform user directories; `LAMBDA_HOME` switches to portable mode (`<root>/{config,data,cache}`), `LAMBDA_USER_HOME` overrides the user home for tests/sandboxes. Managed installs live under `<DataDir>/toolchains/<provider>/`.

### Frontend / GUI

- Pure static HTML/CSS/ES modules in `frontend/dist/`, embedded via `frontend/embed.go` (`//go:embed all:dist`). No npm, bundler, framework, or build step; the only Node usage is optional unit tests in `frontend/tests/`. Do not introduce npm/runtime dependencies.
- `cmd/lambda-gui/service.go` is the sole Wails-bound service (methods take `ctx context.Context` first, return `(T, error)`). Changing its exported signatures requires regenerating bindings with `make bindings` (requires `wails3`).
- Escape all dynamic content; avoid unsafe `innerHTML` injection. Pure functions for formatting/filtering live in `format.js`, `versionfilter.js`, `providerfilter.js` so they can be unit-tested.
- UI forms are schema-driven from `config.Target.Info.Fields`; adding a config target needs no UI change.

## Conventions

- User-facing text (UI, CLI output, plan titles/steps/warnings, errors, logs) is Chinese-first and should stay clear and consistent.
- Never leak tokens/passwords/full auth configs in logs, plans, errors, or DTOs.
- Tests must be hermetic: use `t.TempDir()`, injected fake `core.Executor` / `platform.EnvApplier`, and `httptest.Server`; never access the real network, real user directories, registry, `~/.npmrc`, or PATH. Cover failure paths (conflict detection, rollback, protected-path rejection) when touching engine/core flows.
- Adding a provider: create `internal/providers/<id>/` implementing `core.Provider` and needed optional interfaces, register in `internal/providers/all/all.go`, add tests, and update `README.md` support matrix and `CHANGELOG.md` `[Unreleased]`. See `docs/PROVIDERS.md` for full interface contracts and checklist; `docs/ARCHITECTURE.md` has deeper engine details.
- Do not add unnecessary large dependencies; document any new dependency in `NOTICE`.
