<div align="center">
  <img src="./icon/lambda-256.png" width="200" alt="Lambda"/>
  <h1>Lambda</h1>
  <p>Local toolchain manager</p>
</div>

[简体中文](README.md) · [English](README.en.md)

[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/jeanhua/lambda?include_prereleases&sort=semver)](https://github.com/jeanhua/lambda/releases)

Lambda is a modular, extensible local development toolchain manager. It ships both a **Wails v3 desktop app** and a **command-line tool** that share the same core engine and state.

![Snipaste](./docs/Snipaste.png)

## Features

### Toolchain management
- **Discovery and detection**: detects Go, Rust, Node.js, Java, Python, uv, Flutter and .NET toolchains, Maven, Gradle, CMake, vcpkg, Git, GitHub CLI, Git LFS, plus companion tools such as npm, pnpm, yarn, pip, cargo, dart, pub, mvn, gradle, cmake, ninja, make, msbuild and ccache. Extra scan directories can be added per provider.
- **Install, upgrade and uninstall**: fetches version lists and release archives from official sources, verifies SHA-256 / SHA-512, and atomically installs into Lambda's managed directory. One-click upgrades and uninstalls are supported.
- **Adopt into managed storage**: copies an externally installed toolchain into Lambda's managed directory and registers it as a managed installation (CLI `lambda adopt` or the toolchain detail page), optionally removing the source and activating it. Supports Go, Rust (rustup toolchains only), Node.js, Java, Python, uv, Flutter, .NET, Maven, Gradle, CMake, vcpkg, Git, GitHub CLI and Git LFS.
- **Activation and deactivation**: manages user-level PATH and environment variables reversibly, with automatic backups before changes.
- **Manual plans**: operations that need a system package manager or elevation produce command guidance instead of running automatically.
- **Plan first**: every change is previewed as a plan (steps, scope, estimated size, risks and warnings) before you confirm; results are verified afterwards.

### Mirrors and configuration
- Discovers and edits npm, pnpm, pip, Cargo, Rustup, Go, Maven, Gradle, NuGet and uv configuration, plus pub / Flutter mirror configuration applied through user environment variables.
- Built-in mirror presets such as npmmirror, rsproxy, goproxy.cn, Aliyun Maven, Tsinghua PyPI (including uv), Huawei Cloud NuGet, Flutter China community mirror, Tsinghua TUNA, SJTU and USTC pub mirrors, plus custom values and connectivity tests.
- Preserves comments, unknown fields and line endings; snapshots files before writing so changes can be restored at any time.
- JSON configuration export and import with sensitive fields hidden by default.

### Dependencies and storage
- Scans disk usage of Go, npm, Cargo, Maven, Gradle, pub and uv caches, global packages and workspace project artifacts.
- Cleanup moves items to a restorable quarantine by default; permanent deletion requires explicit confirmation.
- Relocates common directories for Go, Rust, Node.js, Java, Python, uv, Flutter and .NET while updating the corresponding configuration or current-user environment variables.
- Storage statistics are reused while fresh, refreshed periodically in the background on desktop, and can be rescanned manually.

### Health diagnostics and tasks
- Doctor checks PATH, environment variables, activation state, configuration and detection issues, summarizes them by severity, and offers one-click optimization plans.
- The task center runs all mutating operations in the background with live progress, logs, cancellation and persisted history.

### Desktop app
- Native Wails v3 window with dark/light themes and a custom title bar.
- Simplified Chinese and English UI, following the system language or switched manually.
- Search, arrow-key navigation and related-tool shortcuts on the toolchains and configuration pages.
- The settings page groups Workspace / Data directory / Scan directories / Appearance & About into tabs, covering data migration, extra scan directories, language and updates.
- **Auto-update**: checks GitHub Releases at startup and periodically, shows new versions in the sidebar status area, downloads through system proxies and GitHub mirrors, verifies SHA-256, replaces the app binary and restarts automatically with release notes displayed.

### Command line
- Covers everything the desktop app can do, with `--json`, `--dry-run` and `--yes` for scripts and automation.
- Shares its state file with the desktop app, so both can be used interchangeably. See [docs/CLI.md](docs/CLI.md) (Chinese).

## Supported toolchains

| Provider | Detection | Versions / install / upgrade / uninstall | Configuration | Storage & cleanup | Global packages | Diagnostics |
| --- | --- | --- | --- | --- | --- | --- |
| **Go** (`go`) | ✅ PATH, `GOROOT`, common locations, Lambda-managed | ✅ go.dev/dl, managed install + activation | ✅ `go env` (GOPROXY/GOSUMDB/GOPRIVATE/GOPATH/GOBIN/GOCACHE/GOMODCACHE) | ✅ module cache, build cache (relocatable), GOBIN tools | — (GOBIN tools shown on the storage page) | ✅ |
| **Rust** (`rust`) | ✅ PATH, `~/.cargo`, `rustup`, `RUSTUP_HOME`, Lambda-managed | ✅ rustup stable channel, managed rustup/cargo directories | ✅ `config.toml` mirror and `rustup/settings.toml` default toolchain | ✅ registry/git/bin caches, Cargo/Rustup homes (relocatable) | ✅ `cargo install` global tools: uninstall/upgrade | ✅ |
| **Node.js** (`node`) | ✅ PATH, common nvm/fnm/volta locations, Lambda-managed; npm/pnpm/yarn | ✅ nodejs.org/dist (including LTS), managed install | ✅ `.npmrc` (registry/proxy/prefix/cache) and pnpm configuration (registry) | ✅ npm cache and global prefix (relocatable), pnpm/yarn caches | ✅ `npm ls -g`, uninstall/upgrade via npm | ✅ |
| **Java** (`java`) | ✅ PATH, `JAVA_HOME`, common install dirs, SDKMAN, jabba, Lambda-managed; mvn/gradle | ✅ Adoptium Temurin API | ✅ Maven `settings.xml` mirror and `localRepository` | ✅ `~/.m2/repository` (relocatable, custom `localRepository` supported), `~/.gradle/caches` | — (managed by Maven/Gradle) | ✅ |
| **Python** (`python`) | ✅ PATH, `PYTHONHOME`, common pyenv/asdf/uv/conda locations, common install dirs, Lambda-managed; pip | ✅ python-build-standalone (GitHub Releases, 3.x stable/prerelease) | ✅ pip configuration (`index-url` mirror in `pip.conf`/`pip.ini`) and `PIP_CACHE_DIR` on detail page | ✅ pip cache (relocatable) | — | ✅ (`PYTHONHOME` validation and pip checks) |
| **uv** (`uv`) | ✅ PATH, `UV_INSTALL_DIR`, common install dirs (pipx, cargo, Scoop, Homebrew, etc.), Lambda-managed; uvx | ✅ astral-sh/uv GitHub Releases (platform-mapped official archives, SHA-256) | ✅ `uv.toml` mirror configuration (`[[index]]` default index and `python-install-mirror`) and `UV_CACHE_DIR` on the detail page | ✅ uv cache (relocatable) | ✅ `uv tool list --show-paths`, upgraded via `uv tool upgrade` and uninstalled via `uv tool uninstall` | ✅ (`UV_INSTALL_DIR` and PATH consistency checks) |
| **Flutter** (`flutter`) | ✅ PATH, `FLUTTER_ROOT`, common FVM locations, common install dirs, Lambda-managed; bundled Dart SDK and pub | ✅ official Flutter release index `releases_<platform>.json` (stable channel, Windows/macOS `.zip`, Linux `.tar.xz`, SHA-256) | ✅ pub / Flutter mirror configuration (user env vars `PUB_HOSTED_URL` / `FLUTTER_STORAGE_BASE_URL`, with official, Flutter China community, Tsinghua, SJTU and USTC presets) and `PUB_CACHE` / `FLUTTER_ROOT` on the detail page | ✅ pub cache (relocatable) | ✅ `dart pub global list`, upgraded via `dart pub global activate` and uninstalled via `dart pub global deactivate` | ✅ (`FLUTTER_ROOT`, bundled Dart SDK and PATH consistency checks) |
| **.NET** (`dotnet`) | ✅ PATH, `DOTNET_ROOT` / `DOTNET_ROOT(x86|X64|ARM64)`, `~/.dotnet`, common install dirs, Lambda-managed; runtime-only installs listed too | ✅ official `releases-index.json` manifest + installers (SHA-512, LTS/prerelease labels) | ✅ NuGet `NuGet.Config` mirror (`nuget.org` package source) and `NUGET_PACKAGES` / `NUGET_HTTP_CACHE_PATH` on detail page | ✅ NuGet global packages and HTTP cache (relocatable) | — | ✅ (`DOTNET_ROOT` validation and runtime/SDK checks) |
| **C/C++** (`cpp`) | ✅ gcc/g++/clang/clang++/cl, MSVC via vswhere; cmake/ninja/make/msbuild/ccache/vcpkg | ⚠️ component targets + manual plans (winget/brew/apt, etc.) | — | — | — | ✅ |
| **Apache Maven** (`maven`) | ✅ PATH, `MAVEN_HOME` / `M2_HOME`, SDKMAN, Homebrew, Program Files, Lambda-managed | ✅ Maven Central metadata + official Apache archives (SHA-512, archive fallback) | — (mirror managed by the Java provider's `settings.xml`) | — | — | ✅ (JDK dependency and activation consistency checks) |
| **Gradle** (`gradle`) | ✅ PATH, `GRADLE_HOME`, SDKMAN, Homebrew, Program Files, Lambda-managed | ✅ services.gradle.org version list + official distribution (SHA-256) | ✅ `~/.gradle/init.d/lambda-repositories.gradle` (Maven Central mirror rewrite) | — | — | ✅ (JDK dependency and activation consistency checks) |
| **CMake** (`cmake`) | ✅ PATH, Homebrew, Program Files, `/Applications/CMake.app`, `/usr`, `/usr/local`, Lambda-managed | ✅ GitHub Release tags + official archives (SHA-256) | — | — | — | ✅ |
| **vcpkg** (`vcpkg`) | ✅ PATH, `VCPKG_ROOT`, common dirs, Lambda-managed | ✅ GitHub tags and commit validation, shallow clone at pinned tag then official bootstrap (requires git) | — | — | — | ✅ |
| **Git** (`git`) | ✅ PATH, Program Files / user dirs, Scoop, Homebrew, Xcode CLT, `/usr`, `/usr/local`, Lambda-managed | ✅ Windows: GitHub Release + Git for Windows MinGit portable (SHA-256); Linux/macOS: system package manager manual plan | — | — | — | ✅ |
| **GitHub CLI** (`gh`) | ✅ PATH, Program Files / user dirs, Scoop, Homebrew, `/usr/local`, Lambda-managed | ✅ GitHub Release tags + official archives (SHA-256) | — | — | — | ✅ |
| **Git LFS** (`git-lfs`) | ✅ PATH, Program Files / user dirs, Scoop, Homebrew, `/usr/local`, Lambda-managed | ✅ GitHub Release tags + official archives (SHA-256) | — | — | — | ✅ |

Notes:

- C/C++ toolchains are usually managed by the system package manager or Visual Studio Build Tools. Lambda never elevates or silently modifies the system; it provides component targets and manual plans plus activation (PATH) and diagnostics. CMake and vcpkg are standalone build tools managed directly by Lambda.
- Maven and Gradle require a working JDK; Doctor warns when they are installed without one. Gradle mirrors are applied through a managed init script in `init.d`, which is cleaned up when the mirror is removed or switched.
- pnpm configuration is located via `PNPM_CONFIG_HOME` (with `%VAR%` expansion on Windows), `$XDG_CONFIG_HOME/pnpm` and platform defaults. Only `registry` is updated while comments, auth entries and other fields are preserved; when no config exists yet, the target file (`rc`, `auth.ini` or `config.yaml`) is chosen from the pnpm version.
- pip configuration is located via `PIP_CONFIG_FILE`, `%APPDATA%\pip\pip.ini` (Windows) or `$XDG_CONFIG_HOME/pip/pip.conf`, `~/.config/pip/pip.conf` / `~/.pip/pip.conf` (Unix); only `index-url` in existing sections is synchronised and written to `[global]` when missing. The NuGet user config lives at `%APPDATA%\NuGet\NuGet.Config` (Windows) or `~/.nuget/NuGet/NuGet.Config` (macOS/Linux), and only the `nuget.org` source under `<packageSources>` is updated while other sources and comments are preserved.
- On Windows, Git uses the official Git for Windows MinGit portable archive (only its `cmd` directory is added to PATH). On Linux/macOS, Git, GitHub CLI and Git LFS are usually maintained by the system package manager; install and upgrade produce manual commands. GitHub CLI and Git LFS archives are normalized to `<install dir>/bin/<executable>`, with checksums from the official `checksums.txt` and clearsigned `sha256sums.asc`.
- On macOS, the official `CMake.app` bundle is expanded so the layout matches `<install dir>/bin/cmake` on Linux/Windows.
- Python packages come from python-build-standalone (`install_only` archives) and only the interpreter directory is added to PATH. .NET packages come from the official release manifest; activation sets `DOTNET_ROOT` and adds the executable directory to PATH.
- uv configuration is located via `UV_CONFIG_FILE` (a null device disables it), `%APPDATA%\uv\uv.toml` (Windows) or `$XDG_CONFIG_HOME/uv/uv.toml`, `~/.config/uv/uv.toml` (Unix). The default mirror is written as an `[[index]]` entry (`name = "lambda-mirror"`, `default = true`) while preserving comments and other fields; when `UV_DEFAULT_INDEX`, `UV_INDEX_URL` or `UV_PYTHON_INSTALL_MIRROR` environment variables are set, Lambda warns that they take precedence.
- uv packages come from astral-sh/uv GitHub Releases for the current platform (Windows `.zip`, Linux/macOS `.tar.gz`). Lambda prefers the SHA-256 digest on the release asset and falls back to a sibling `.sha256` checksum file; installation is refused when no valid checksum is available. The uv cache defaults to `%LOCALAPPDATA%\uv\cache` (Windows) or `$XDG_CACHE_HOME/uv`, `~/.cache/uv` (Unix) and can be relocated via `UV_CACHE_DIR`.
- Flutter detection reads SDK version files only (it does not run `flutter --version`); the Dart SDK and pub are bundled with the Flutter SDK, and Linux packages use `.tar.xz`. Activation adds the SDK `bin` directory to PATH; pub mirror settings are applied through user environment variables without modifying system-level configuration.
- Other toolchains or version managers (e.g. Deno) can be added through the Provider SPI; see [docs/PROVIDERS.md](docs/PROVIDERS.md) (Chinese).

## Download and run

Download the artifact for your platform from [GitHub Releases](https://github.com/jeanhua/lambda/releases) and verify it against `SHA256SUMS`:

- `lambda-<version>-<os>-<arch>.{zip|tar.gz}`: command-line tool
- `lambda-gui-<version>-<os>-<arch>.{zip|tar.gz}`: desktop app (Windows amd64, Linux amd64, macOS arm64/amd64)

Artifacts are unsigned by default; some systems need to allow them in system settings on first launch. The desktop app includes the Chinese/English UI switch and auto-update, so the desktop build is recommended for most users.

```bash
lambda scan                        # detect installed toolchains
lambda doctor                      # environment diagnostics
lambda install go 1.25.0 --activate
lambda config set go.env --preset goproxy.cn
lambda deps scan
lambda --help                      # full command reference
```

## Data directories

All Lambda data lives in per-user directories and can be removed or migrated cleanly:

| Platform | Config / state | Cache | Managed toolchains |
| --- | --- | --- | --- |
| Windows | `%APPDATA%\Lambda`, `%LOCALAPPDATA%\Lambda` | `%LOCALAPPDATA%\Lambda\cache` | `%LOCALAPPDATA%\Lambda\toolchains` |
| macOS | `~/Library/Application Support/Lambda` | `~/Library/Caches/Lambda` | `~/Library/Application Support/Lambda/toolchains` |
| Linux | `$XDG_CONFIG_HOME/lambda`, `$XDG_DATA_HOME/lambda` | `$XDG_CACHE_HOME/lambda` | `$XDG_DATA_HOME/lambda/toolchains` |

- Set `LAMBDA_HOME=<dir>` for portable mode: config, data and cache are written to `<dir>/{config,data,cache}`.
- In non-portable mode, change the data directory and migrate existing data from Desktop "Settings → Data directory" or `lambda settings data-dir`.
- Add extra scan directories per toolchain from Desktop "Settings → Scan directories" or `lambda settings scan-dir` when environment variables are not configured.
- State lives in `<DataDir>/state.json`; tasks, config snapshots, quarantine and environment backups live under `<DataDir>/{tasks,snapshots/config,quarantine,env-backups}/`.

## Documentation

- [Command-line manual](docs/CLI.md) (Chinese)
- [Architecture](docs/ARCHITECTURE.md) (Chinese)
- [Provider development guide](docs/PROVIDERS.md) (Chinese)
- [Development guide](docs/DEVELOPMENT.md) (Chinese)
- [Release process](docs/RELEASING.md) (Chinese)
- [Contributing](CONTRIBUTING.md) · [Changelog](CHANGELOG.md) · [Security](SECURITY.md)

## License

[Apache License 2.0](LICENSE) © 2026 jeanhua. Third-party notices are listed in [NOTICE](NOTICE).
