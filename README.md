# Lambda — 本地工具链管理器

[![CI](https://github.com/jeanhua/lambda/actions/workflows/ci.yml/badge.svg)](https://github.com/jeanhua/lambda/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

Lambda 是一个模块化、可扩展的本地开发工具链管理器，同时提供 **Wails v3 桌面应用** 与 **命令行工具**，二者共享同一套核心引擎与状态。

它可以帮你：

- 🔍 **一键检测**本机的 Go、Rust、Node.js、Java、C/C++ 工具链，以及 Maven、Gradle、CMake、vcpkg 等构建工具，还有 npm、cargo、mvn、gradle、cmake、ninja、make、msbuild、ccache 等配套工具；
- 📦 **一键安装、升级、卸载**语言工具链与构建工具（全部来自官方源并校验 SHA-256 / SHA-512）；
- 🪞 **管理镜像与配置**：npm、pnpm、Cargo、Go、Maven、Gradle 的常用镜像预设、自定义值、连通性测试；
- 🗂 **管理依赖与磁盘占用**：查看并清理 Go/npm/Cargo/Maven/Gradle 缓存、全局 npm 包、Cargo 全局工具、工作区项目产物，支持隔离区恢复与缓存迁移；
- 🩺 **健康诊断**：检查 PATH、环境变量、激活状态、配置与检测异常；
- 🧾 **任务中心**：所有修改操作都先生成可审阅的方案，再在后台任务中执行，提供实时进度、日志、取消与历史记录。

## 核心理念：计划 → 预览 → 应用 → 校验

Lambda 不会在「检测」或「生成方案」阶段修改任何东西。

1. **Plan（计划）**：根据当前状态生成一份只读方案，列出每一步的目标、风险和说明；无法自动完成的系统级操作会生成「手动方案」，只展示需要你亲自执行的命令。
2. **Preview（预览）**：CLI 会打印完整方案并请求确认（`--yes` 可跳过，`--dry-run` 只预览）；GUI 以确认对话框展示。
3. **Apply（应用）**：真正执行时作为后台任务运行，写入配置前自动创建快照，失败时尽力回滚。
4. **Verify（校验）**：写入后回读校验；任务完成状态、日志与退出信息都会被持久化。

### 安全设计要点

- **从不自动提权**：Windows UAC / sudo 由你自行完成；系统级安装（如 MSVC、via winget/brew/apt）只给出手动命令。
- **可逆的用户环境修改**：激活工具链通过 Windows 注册表（`HKCU`）或 Unix 受管 `env.sh` 与带标记的 shell 配置块完成，修改前自动备份，停用/切换时清理旧条目。
- **受保护路径**：拒绝清理根目录、用户主目录、Lambda 数据/配置/托管目录以及其上级目录。
- **隔离区**：默认清理是移入隔离区而非永久删除；永久删除必须显式确认并标记为破坏性操作。
- **配置快照**：修改 `.npmrc`、pnpm 配置、`config.toml`、`settings.xml`、Gradle 初始化脚本、`go env` 前自动快照，可随时回滚；恢复前还会再次快照当前内容。
- **保留未知内容**：配置编辑保留注释、未知字段、认证条目与行尾风格。
- **敏感信息保护**：日志、方案与配置导出默认遮盖敏感字段（如令牌）；只有显式 `--include-secrets` 才会导出。
- **仅扫描你添加的工作区**：项目产物扫描只发生在用户显式配置的工作区根目录，且不跟随符号链接。
- **下载与解压安全**：官方源下载、SHA-256 / SHA-512 校验、原子落盘；压缩包解压拒绝路径穿越、绝对路径与越界符号链接。
- **受控的包管理**：全局包通过 `npm uninstall -g` / `cargo uninstall` 等原生包管理器命令操作，绝不直接删除全局包目录。

## 支持的工具链

| Provider | 检测 | 版本列表/安装/升级/卸载 | 配置管理 | 存储与清理 | 全局包 | 诊断 |
| --- | --- | --- | --- | --- | --- | --- |
| **Go** (`go`) | ✅ PATH、`GOROOT`、常见位置、Lambda 托管 | ✅ go.dev/dl，托管安装 + 激活 | ✅ `go env`（GOPROXY/GOSUMDB/GOPRIVATE） | ✅ 模块缓存、构建缓存（可迁移）、GOBIN 工具 | —（GOBIN 工具在存储页展示） | ✅ |
| **Rust** (`rust`) | ✅ PATH、`~/.cargo`、`rustup`、`RUSTUP_HOME`、Lambda 托管 | ✅ rustup 稳定通道，管理 rustup/cargo 目录 | ✅ `config.toml` 镜像（crates.io 替换源） | ✅ registry/git/bin 缓存 | ✅ `cargo install` 全局工具卸载/升级 | ✅ |
| **Node.js** (`node`) | ✅ PATH、nvm/fnm/volta 常见位置、Lambda 托管；npm/pnpm/yarn | ✅ nodejs.org/dist（含 LTS），托管安装 | ✅ `.npmrc`（registry/proxy）与 pnpm 配置（registry） | ✅ npm 缓存（可迁移）、pnpm/yarn 缓存 | ✅ `npm ls -g`、通过 npm 卸载/升级 | ✅ |
| **Java** (`java`) | ✅ PATH、`JAVA_HOME`、常见安装目录、SDKMAN、jabba、Lambda 托管；mvn/gradle | ✅ Adoptium Temurin API | ✅ Maven `settings.xml` 镜像 | ✅ `~/.m2/repository`、`~/.gradle/caches` | —（由 Maven/Gradle 管理） | ✅ |
| **C/C++** (`cpp`) | ✅ gcc/g++/clang/clang++/cl、vswhere 定位 MSVC；cmake/ninja/make/msbuild/ccache/vcpkg | ⚠️ 组件目标 + 手动方案（winget/brew/apt 等） | — | — | — | ✅ |
| **Apache Maven** (`maven`) | ✅ PATH、`MAVEN_HOME` / `M2_HOME`、SDKMAN、Homebrew、Program Files、Lambda 托管 | ✅ Maven Central 元数据 + Apache 官方发行包（SHA-512，主站失败时回退 archive） | —（镜像由 Java provider 的 `settings.xml` 管理） | — | — | ✅（含 JDK 依赖与激活一致性检查） |
| **Gradle** (`gradle`) | ✅ PATH、`GRADLE_HOME`、SDKMAN、Homebrew、Program Files、Lambda 托管 | ✅ services.gradle.org 版本清单 + 官方分发包（SHA-256） | ✅ `~/.gradle/init.d/lambda-repositories.gradle`（Maven Central 镜像重写） | — | — | ✅（含 JDK 依赖与激活一致性检查） |
| **CMake** (`cmake`) | ✅ PATH、Homebrew、Program Files、`/Applications/CMake.app`、`/usr`、`/usr/local`、Lambda 托管 | ✅ GitHub Release 标签 + 官方发行包（SHA-256） | — | — | — | ✅ |
| **vcpkg** (`vcpkg`) | ✅ PATH、`VCPKG_ROOT`、常见目录、Lambda 托管 | ✅ GitHub 标签与提交校验，浅克隆固定标签后运行官方 bootstrap（需要 git） | — | — | — | ✅ |

> 说明：
> - C/C++ 工具链通常由系统包管理器或 Visual Studio Build Tools 管理，Lambda 不会自动提权或静默修改系统，因此提供组件目标（推荐 / MSVC / LLVM / CMake / Ninja / GCC）与需要你手动执行的安装、升级、卸载命令（手动方案），并支持激活（PATH）与诊断。CMake 与 vcpkg 则作为独立构建工具由 Lambda 直接检测、安装、升级和卸载。
> - Maven 与 Gradle 需要可用的 JDK 才能运行；检测到安装但缺少 JDK 时，Doctor 会给出提示。Gradle 配置通过在 `init.d` 写入受管初始化脚本，将 Maven Central 镜像地址重写到 `beforeSettings` / `beforeProject`，删除或切换镜像时会清理该脚本。
> - pnpm 配置会按 `PNPM_CONFIG_HOME`（Windows 下支持 `%VAR%` 展开）、`$XDG_CONFIG_HOME/pnpm` 与平台默认目录（macOS `~/Library/Preferences/pnpm`、Windows `%LOCALAPPDATA%\pnpm\config` 等）自动定位配置目录，在 `config.yaml` / `auth.ini` / `rc` 中保留注释、认证条目与其他字段，仅更新 `registry`。目录中尚无 pnpm 配置文件时会探测 `pnpm --version`：pnpm 10 及更早版本优先写入 `rc`，较新版本写入 `auth.ini`/`config.yaml`；已有配置文件时沿用原文件。
> - CMake 在 macOS 上安装官方 `CMake.app` 发行包时会自动展开 `CMake.app/Contents`，保持与 Linux/Windows 一致的 `<安装目录>/bin/cmake` 布局。
> - 其他工具链或版本管理器（Python、.NET、Deno 等）可通过 Provider SPI 增量扩展，见 [docs/PROVIDERS.md](docs/PROVIDERS.md)。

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

## 使用

### 桌面端

启动 `lambda-gui` 后，左侧导航包含：

- **概览**：按「语言工具链 / 构建与包管理工具」分组展示工具状态、告警与快捷操作；
- **工具链**：左侧可搜索的提供者侧边栏（支持 `Ctrl+K` 聚焦搜索、方向键切换），右侧展示检测结果、同生态相关工具、相关安装/升级/卸载/激活/停用、可用更新以及版本安装；
- **镜像与配置**：左侧按工具分组的配置目标列表（支持搜索与 `Ctrl+K`）、动态表单、预设、连通性测试、快照回滚、导出/导入迁移包；
- **依赖与空间**：存储占用、全局包、工作区目录、隔离区、清理与迁移；
- **健康诊断**：Doctor 发现与建议；
- **任务与日志**：实时进度、日志与历史；
- **设置与关于**：数据目录、版本信息、主题模式（默认跟随系统的深浅色设置，也可固定为深色或浅色）。

桌面端与 CLI 共用状态文件，可以随时在两者之间切换操作。

### 网络与代理

Lambda 的 HTTP 请求（版本列表、下载、镜像连通性测试等）按以下优先级选择代理：

1. 标准代理环境变量 `HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY` 与 `NO_PROXY`（设置后优先于系统代理）；
2. 未设置代理环境变量时，自动读取操作系统系统代理：Windows 读取注册表 `Internet Settings`（`ProxyEnable` / `ProxyServer` / `ProxyOverride`），macOS 读取 `scutil --proxy`；
3. 系统未启用代理时直连。回环地址（`localhost`、`127.0.0.1`、`::1`）始终直连。

系统代理地址支持 `http://`、`socks5://` 以及 Windows 常见的 `host:port` 写法。PAC 自动配置脚本暂不解析；若系统仅配置了 PAC，可手动设置 `HTTPS_PROXY` / `HTTP_PROXY` 环境变量后重启 Lambda。

### 命令行

```bash
lambda version                     # 版本与数据目录
lambda providers                   # 列出已注册 provider 与能力
lambda scan                        # 一键只读检测所有工具链
lambda scan --provider go          # 只检测 Go
lambda list [provider]             # 列出已检测安装
lambda versions go                 # 列出可安装版本
lambda install go 1.25.0 --activate --yes   # 生成方案、确认、安装并激活
lambda upgrade go <installation-id>
lambda uninstall go <installation-id>
lambda activate go <installation-id>
lambda deactivate go
lambda updates                     # 检查可用更新

lambda config list
lambda config show npm.user
lambda config set npm.user --preset npmmirror
lambda config set cargo.user --set registry=sparse+https://rsproxy.cn/index/
lambda config test npm.user
lambda config snapshots [target-id]
lambda config restore <snapshot-id>
lambda config export -o lambda-config.json          # 敏感字段默认遮盖
lambda config export --include-secrets -o full.json
lambda config import lambda-config.json --yes

lambda deps scan                   # 存储占用、全局包、工作区产物
lambda deps clean <location-id> [--permanent]
lambda deps relocate <location-id> <destination> [--remove-old]
lambda deps quarantine list
lambda deps quarantine restore <quarantine-id>
lambda deps quarantine purge <quarantine-id>
lambda deps package uninstall <package-id>
lambda deps package upgrade <package-id>
lambda settings workspace add D:\code
lambda settings workspace remove D:\code
lambda doctor
lambda task list
lambda task show <task-id>
lambda task cancel <task-id>
```

全局参数：

- `--json`：机器可读输出（进度与确认提示写入 stderr，stdout 保持干净）；
- `--yes, -y`：跳过确认（非交互环境下必须显式提供；破坏性操作仍建议 `--dry-run` 先检查）；
- `--dry-run`：只生成并展示方案，不执行；
- `--no-color`：禁用颜色。

退出码：`0` 成功（手动方案也返回 0，命令会打印在输出中）；`1` 一般错误；`130` 被用户中断。

更多示例与输出说明见 [docs/CLI.md](docs/CLI.md)。

## 数据目录

Lambda 的所有数据都位于用户级目录，可完全卸载/迁移：

| 平台 | 配置/状态 | 缓存 | 托管工具链 |
| --- | --- | --- | --- |
| Windows | `%APPDATA%\Lambda`、`%LOCALAPPDATA%\Lambda` | `%LOCALAPPDATA%\Lambda\cache` | `%LOCALAPPDATA%\Lambda\toolchains` |
| macOS | `~/Library/Application Support/Lambda` | `~/Library/Caches/Lambda` | `~/Library/Application Support/Lambda/toolchains` |
| Linux | `$XDG_CONFIG_HOME/lambda`、`$XDG_DATA_HOME/lambda` | `$XDG_CACHE_HOME/lambda` | `$XDG_DATA_HOME/lambda/toolchains` |

便携/隔离模式：设置环境变量 `LAMBDA_HOME=<目录>` 后，配置、数据与缓存都会写到 `<目录>/config`、`<目录>/data`、`<目录>/cache`。测试与沙箱中还可以用 `LAMBDA_USER_HOME` 覆盖用于查找工具配置的用户主目录。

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
    golang/ rust/ node/ java/ cpp/ buildtools/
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

- 新增工具链或构建工具：实现 `internal/core/provider.go` 中的接口并在 `internal/providers/all` 注册，详见 [docs/PROVIDERS.md](docs/PROVIDERS.md)。在 `Info()` 中设置 `Category`（`toolchain` / `tool`）与 `Ecosystem` 后，前端会自动归入对应的侧边栏分组并展示同生态相关工具。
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

不盲目统一设置 `CGO_ENABLED=0`：CLI 交叉编译可静态构建；Linux GUI 使用 `-tags production,purego,gtk3` 与 `CGO_ENABLED=0` 的纯 Go 后端（运行时需要 GTK3/WebKit2GTK 库），发布流水线中的 macOS GUI 同样使用 `production,purego` 纯 Go 后端交叉编译；本地 macOS `make build-gui` 默认使用系统工具链。不使用 UPX，产物默认不签名，发布时提供 `SHA256SUMS` 与 GitHub 构建来源证明。

## 许可证

[Apache License 2.0](LICENSE) © 2026 jeanhua。第三方组件声明见 [NOTICE](NOTICE)。
