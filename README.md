<div align="center">
  <img src="./icon/lambda-256.png" width="200" alt="Lambda"/>
  <h1>Lambda</h1>
  <p>本地工具链管理器</p>
</div>

[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

Lambda 是一个模块化、可扩展的本地开发工具链管理器，同时提供 **Wails v3 桌面应用** 与 **命令行工具**，二者共享同一套核心引擎与状态。

它可以帮你：

- **一键检测**本机的 Go、Rust、Node.js、Java、C/C++、Python、.NET 工具链，Maven、Gradle、CMake、vcpkg 等构建工具，以及 Git、GitHub CLI、Git LFS 等版本控制工具，还有 npm、cargo、mvn、gradle、cmake、ninja、make、msbuild、ccache、pip 等配套工具；可为每个 provider 手动指定额外的检测目录，未设置环境变量时也能发现工具链；
- **一键安装、升级、卸载**语言工具链、构建工具与版本控制工具（全部来自官方源并校验 SHA-256 / SHA-512）；
- **管理镜像与配置**：npm、pnpm、Cargo、Go、Maven、Gradle 的常用镜像预设、自定义值、连通性测试；
- **管理依赖与磁盘占用**：查看并清理 Go/npm/Cargo/Maven/Gradle 缓存、全局 npm 包、Cargo 全局工具、工作区项目产物，支持隔离区恢复与缓存迁移；
- **健康诊断**：检查 PATH、环境变量、激活状态、配置与检测异常；

## 支持的工具链

| Provider | 检测 | 版本列表/安装/升级/卸载 | 配置管理 | 存储与清理 | 全局包 | 诊断 |
| --- | --- | --- | --- | --- | --- | --- |
| **Go** (`go`) | ✅ PATH、`GOROOT`、常见位置、Lambda 托管 | ✅ go.dev/dl，托管安装 + 激活 | ✅ `go env`（GOPROXY/GOSUMDB/GOPRIVATE） | ✅ 模块缓存、构建缓存（可迁移）、GOBIN 工具 | —（GOBIN 工具在存储页展示） | ✅ |
| **Rust** (`rust`) | ✅ PATH、`~/.cargo`、`rustup`、`RUSTUP_HOME`、Lambda 托管 | ✅ rustup 稳定通道，管理 rustup/cargo 目录 | ✅ `config.toml` 镜像（crates.io 替换源） | ✅ registry/git/bin 缓存 | ✅ `cargo install` 全局工具卸载/升级 | ✅ |
| **Node.js** (`node`) | ✅ PATH、nvm/fnm/volta 常见位置、Lambda 托管；npm/pnpm/yarn | ✅ nodejs.org/dist（含 LTS），托管安装 | ✅ `.npmrc`（registry/proxy）与 pnpm 配置（registry） | ✅ npm 缓存（可迁移）、pnpm/yarn 缓存 | ✅ `npm ls -g`、通过 npm 卸载/升级 | ✅ |
| **Java** (`java`) | ✅ PATH、`JAVA_HOME`、常见安装目录、SDKMAN、jabba、Lambda 托管；mvn/gradle | ✅ Adoptium Temurin API | ✅ Maven `settings.xml` 镜像 | ✅ `~/.m2/repository`、`~/.gradle/caches` | —（由 Maven/Gradle 管理） | ✅ |
| **Python** (`python`) | ✅ PATH、`PYTHONHOME`、pyenv/asdf/uv/conda 常见位置、常见安装目录、Lambda 托管；pip | ✅ python-build-standalone（GitHub Releases，含 3.x 稳定版/预发布版） | — | ✅ pip 缓存 | — | ✅（含 `PYTHONHOME` 校验与 pip 检查） |
| **.NET** (`dotnet`) | ✅ PATH、`DOTNET_ROOT` / `DOTNET_ROOT(x86|X64|ARM64)`、`~/.dotnet`、常见安装目录、Lambda 托管；仅运行时安装也会列出 | ✅ 官方 `releases-index.json` 版本清单 + 安装包（SHA-512，含 LTS / 预览标签） | — | ✅ NuGet 全局包与 HTTP 缓存 | — | ✅（含 `DOTNET_ROOT` 校验与运行时/SDK 检查） |
| **C/C++** (`cpp`) | ✅ gcc/g++/clang/clang++/cl、vswhere 定位 MSVC；cmake/ninja/make/msbuild/ccache/vcpkg | ⚠️ 组件目标 + 手动方案（winget/brew/apt 等） | — | — | — | ✅ |
| **Apache Maven** (`maven`) | ✅ PATH、`MAVEN_HOME` / `M2_HOME`、SDKMAN、Homebrew、Program Files、Lambda 托管 | ✅ Maven Central 元数据 + Apache 官方发行包（SHA-512，主站失败时回退 archive） | —（镜像由 Java provider 的 `settings.xml` 管理） | — | — | ✅（含 JDK 依赖与激活一致性检查） |
| **Gradle** (`gradle`) | ✅ PATH、`GRADLE_HOME`、SDKMAN、Homebrew、Program Files、Lambda 托管 | ✅ services.gradle.org 版本清单 + 官方分发包（SHA-256） | ✅ `~/.gradle/init.d/lambda-repositories.gradle`（Maven Central 镜像重写） | — | — | ✅（含 JDK 依赖与激活一致性检查） |
| **CMake** (`cmake`) | ✅ PATH、Homebrew、Program Files、`/Applications/CMake.app`、`/usr`、`/usr/local`、Lambda 托管 | ✅ GitHub Release 标签 + 官方发行包（SHA-256） | — | — | — | ✅ |
| **vcpkg** (`vcpkg`) | ✅ PATH、`VCPKG_ROOT`、常见目录、Lambda 托管 | ✅ GitHub 标签与提交校验，浅克隆固定标签后运行官方 bootstrap（需要 git） | — | — | — | ✅ |
| **Git** (`git`) | ✅ PATH、Program Files / 用户目录、Scoop、Homebrew、Xcode CLT、`/usr`、`/usr/local`、Lambda 托管 | ✅ Windows：GitHub Release + Git for Windows MinGit 便携包（SHA-256）；Linux/macOS：系统包管理器手动方案 | — | — | — | ✅ |
| **GitHub CLI** (`gh`) | ✅ PATH、Program Files / 用户目录、Scoop、Homebrew、`/usr/local`、Lambda 托管 | ✅ GitHub Release 标签 + 官方发行包（SHA-256） | — | — | — | ✅ |
| **Git LFS** (`git-lfs`) | ✅ PATH、Program Files / 用户目录、Scoop、Homebrew、`/usr/local`、Lambda 托管 | ✅ GitHub Release 标签 + 官方发行包（SHA-256） | — | — | — | ✅ |

> 说明：
> - C/C++ 工具链通常由系统包管理器或 Visual Studio Build Tools 管理，Lambda 不会自动提权或静默修改系统，因此提供组件目标（推荐 / MSVC / LLVM / CMake / Ninja / GCC）与需要你手动执行的安装、升级、卸载命令（手动方案），并支持激活（PATH）与诊断。CMake 与 vcpkg 则作为独立构建工具由 Lambda 直接检测、安装、升级和卸载。
> - Maven 与 Gradle 需要可用的 JDK 才能运行；检测到安装但缺少 JDK 时，Doctor 会给出提示。Gradle 配置通过在 `init.d` 写入受管初始化脚本，将 Maven Central 镜像地址重写到 `beforeSettings` / `beforeProject`，删除或切换镜像时会清理该脚本。
> - pnpm 配置会按 `PNPM_CONFIG_HOME`（Windows 下支持 `%VAR%` 展开）、`$XDG_CONFIG_HOME/pnpm` 与平台默认目录（macOS `~/Library/Preferences/pnpm`、Windows `%LOCALAPPDATA%\pnpm\config` 等）自动定位配置目录，在 `config.yaml` / `auth.ini` / `rc` 中保留注释、认证条目与其他字段，仅更新 `registry`。目录中尚无 pnpm 配置文件时会探测 `pnpm --version`：pnpm 10 及更早版本优先写入 `rc`，较新版本写入 `auth.ini`/`config.yaml`；已有配置文件时沿用原文件。
> - CMake 在 macOS 上安装官方 `CMake.app` 发行包时会自动展开 `CMake.app/Contents`，保持与 Linux/Windows 一致的 `<安装目录>/bin/cmake` 布局。
> - Git 在 Windows 上使用官方 Git for Windows 的 MinGit 便携压缩包（精简版，不含 Git Bash / GUI，激活时仅将 `cmd` 目录加入 PATH）；Git、GitHub CLI 与 Git LFS 在 Linux/macOS 上通常由系统包管理器维护，安装与升级会给出需要手动执行的命令。GitHub CLI 与 Git LFS 的归档会规范化为 `<安装目录>/bin/<可执行文件>`，校验和分别取自官方 `checksums.txt` 与 clearsigned `sha256sums.asc`。
> - Python 安装包来自 python-build-standalone（`install_only` 归档），仅将解释器所在目录加入 PATH，不会设置 `PYTHONHOME`；.NET 安装包来自官方发行清单，激活时同时把安装根目录写入 `DOTNET_ROOT` 并将可执行文件目录加入 PATH。
> - 其他工具链或版本管理器（Deno 等）可通过 Provider SPI 增量扩展，见 [docs/PROVIDERS.md](docs/PROVIDERS.md)。

## 安装

### 下载预构建产物

从 [GitHub Releases](https://github.com/jeanhua/lambda/releases) 下载对应平台的 `lambda`（CLI）或 `lambda-gui`（桌面端）压缩包，并核对 `SHA256SUMS`。产物默认未签名，部分系统首次运行可能需要手动允许。

### 从源码构建

环境要求：Go 1.27+（以 `go.mod` 为准）。GUI 使用 Wails v3。**前端不需要 Node.js / npm / 任何前端构建工具**。

```bash
# 构建 CLI（最小化参数）
make build-cli VERSION=0.1.0

# 构建桌面端（需要 C 编译器 / 平台 WebView 开发依赖，见下）
make build-gui VERSION=0.1.0

# 运行测试
make test
```

Windows 上桌面端需要 WebView2 Runtime（Windows 11 通常已预装），并自动内嵌已提交的 `cmd/lambda-gui/wails_windows_*.syso` 图标、清单与版本资源；Linux 默认使用 purego 纯 Go 后端，运行时需要 GTK3 与 WebKit2GTK 4.1 系统库（无需开发头文件）；macOS 使用系统 WebKit，`make build-gui` 默认使用系统工具链（cgo 后端），发布流水线则使用 purego 交叉编译。

## 数据目录

Lambda 的所有数据都位于用户级目录，可完全卸载/迁移：

| 平台 | 配置/状态 | 缓存 | 托管工具链 |
| --- | --- | --- | --- |
| Windows | `%APPDATA%\Lambda`、`%LOCALAPPDATA%\Lambda` | `%LOCALAPPDATA%\Lambda\cache` | `%LOCALAPPDATA%\Lambda\toolchains` |
| macOS | `~/Library/Application Support/Lambda` | `~/Library/Caches/Lambda` | `~/Library/Application Support/Lambda/toolchains` |
| Linux | `$XDG_CONFIG_HOME/lambda`、`$XDG_DATA_HOME/lambda` | `$XDG_CACHE_HOME/lambda` | `$XDG_DATA_HOME/lambda/toolchains` |

便携/隔离模式：设置环境变量 `LAMBDA_HOME=<目录>` 后，配置、数据与缓存都会写到 `<目录>/config`、`<目录>/data`、`<目录>/cache`。测试与沙箱中还可以用 `LAMBDA_USER_HOME` 覆盖用于查找工具配置的用户主目录。

### 修改数据目录与迁移

非便携模式下可通过配置文件 `<ConfigDir>/config.json`（`{"dataDir": "<新目录>"}`，留空或删除该字段即恢复默认）覆盖数据目录，也可使用命令或桌面端「设置」页修改：

```bash
lambda settings data-dir show                    # 查看当前数据目录与默认目录
lambda settings data-dir set D:\lambda-data      # 生成迁移方案（默认复制现有数据）并预览/确认
lambda settings data-dir set D:\lambda-data --migrate=false   # 仅切换目录，不迁移
lambda settings data-dir set D:\lambda-data --remove-old      # 迁移并校验后删除旧目录（破坏性）
lambda settings data-dir default                 # 恢复默认数据目录（默认迁移现有数据）
```

迁移方案会复制数据到新目录、重映射状态中的路径与托管安装 ID、更新激活过的环境变量（PATH / 环境变量指向新位置），并写入新的 `config.json`；默认保留旧目录，失败时自动回滚且不修改运行时路径。Windows 下默认缓存位于数据目录内，会随数据目录一起迁移；独立缓存目录保持不变。

### 手动检测目录

如果工具链未加入 PATH 且未设置对应环境变量（如 `GOROOT`、`JAVA_HOME`、`PYTHONHOME`、`DOTNET_ROOT`），可在桌面端「设置 → 手动检测目录」或 CLI 中为指定 provider 添加额外扫描目录：

```bash
lambda settings scan-dir list
lambda settings scan-dir add go D:\go-sdk
lambda settings scan-dir add python D:\Python312 D:\Python311
lambda settings scan-dir remove python D:\Python311
lambda settings scan-dir set java D:\jdk-21
lambda settings scan-dir clear java
```

检测目录必须为已存在的绝对路径，每个 provider 最多 50 个，会自动去重并持久化到 `state.json`；每个 provider 的检测会额外扫描这些目录，Doctor 也会对无效目录给出提示。

- 状态文件：`<DataDir>/state.json`（选择、激活记录、工作区目录等）；
- 任务与日志：`<DataDir>/tasks/`；
- 配置快照：`<DataDir>/snapshots/config/`；
- 隔离区：`<DataDir>/quarantine/`（含 `index.json` 索引）；
- 环境修改备份：`<DataDir>/env-backups/`。

## 项目结构

```text
cmd/
  lambda/             CLI 入口（Cobra）
  lambda-gui/         Wails v3 桌面端入口与绑定服务
internal/
  core/               Provider SPI、注册表、运行时与路径
  domain/             共享数据模型（Plan、Task、Config、Storage 等）
  planner/            Plan/Apply 执行模型与手动方案
  config/             配置目标读写、预设、TOML/XML/INI/go env 编辑器、HTTP 测试
  engine/             编排核心：检测、安装、激活、配置、依赖、隔离、迁移、诊断、任务
  providers/
    all/              内置 provider 聚合注册
    golang/ rust/ node/ java/ python/ dotnet/ cpp/ buildtools/ gittools/
  fetch/              经校验的 HTTP 下载与安全归档解压
  fsutil/             原子写入、复制、测量、只读安全删除
  platform/           OS 路径、进程执行、系统/环境代理发现、用户环境修改（注册表 / shell 配置块）
  store/              状态与配置快照持久化
  app/                应用装配（共享给 CLI 与 GUI）
  cli/                命令行实现
frontend/
  embed.go            嵌入静态前端资源
  dist/               纯 HTML/CSS/ES 模块前端 + 生成的 Wails JS 绑定
  tests/              Node 内置测试运行器的前端单元测试（可选，不参与构建）
build/                应用图标与平台构建资源
docs/                 架构、Provider 开发、CLI、发布说明
scripts/              发布说明提取等辅助脚本
.github/workflows/    CI 与 Release 流水线
```

## 开发

```bash
make fmt          # gofmt
make vet          # go vet ./...
make test         # go test ./...
make test-js      # node --test "frontend/tests/*.test.js"（Node 22+；如果没有 Node 可跳过，不影响构建）
make bindings     # 重新生成 Wails JS 绑定（需要 wails3 CLI）
make verify       # fmt 检查 + vet + test
```

- 新增工具链或构建工具：实现 `internal/core/provider.go` 中的接口并在 `internal/providers/all` 注册，详见 [docs/PROVIDERS.md](docs/PROVIDERS.md)。在 `Info()` 中设置 `Category`（`toolchain` / `tool` / `vcs`）与 `Ecosystem` 后，前端会自动归入对应的侧边栏分组并展示同生态相关工具。
- 架构说明：[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。
- 发布流程：[docs/RELEASING.md](docs/RELEASING.md)。
- 贡献指南：[CONTRIBUTING.md](CONTRIBUTING.md)。
- 安全策略：[SECURITY.md](SECURITY.md)。

## 构建参数

发布构建使用最小化参数：

```bash
# CLI
go build -trimpath -ldflags="-s -w -X main.version=0.1.0 -X main.commit=<sha> -X main.buildDate=<iso8601>" -o lambda ./cmd/lambda

# GUI（生产标签禁用调试工具；Windows 使用 GUI 子系统，并自动内嵌 wails_windows_amd64.syso 资源）
go build -tags production -trimpath -ldflags="-s -w -H windowsgui -X main.version=0.1.0 -X main.commit=<sha> -X main.buildDate=<iso8601>" -o lambda-gui.exe ./cmd/lambda-gui
```

## 许可证

[Apache License 2.0](LICENSE) © 2026 jeanhua。第三方组件声明见 [NOTICE](NOTICE)。
