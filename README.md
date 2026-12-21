<div align="center">
  <img src="./icon/lambda-256.png" width="200" alt="Lambda"/>
  <h1>Lambda</h1>
  <p>本地工具链管理器</p>
</div>

[简体中文](README.md) · [English](README.en.md)

[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/jeanhua/lambda?include_prereleases&sort=semver)](https://github.com/jeanhua/lambda/releases)

Lambda 是一个模块化、可扩展的本地开发工具链管理器，提供 **Wails v3 桌面应用** 与 **命令行工具**，二者共享同一套核心引擎与状态文件。

![Snipaste](./docs/Snipaste.png)

## 功能特性

### 工具链管理
- **发现与检测**：自动检测 Go、Rust、Node.js、Java、Python、uv、Flutter、.NET 工具链，Maven、Gradle、CMake、vcpkg、Git、GitHub CLI、Git LFS，以及 npm、pnpm、yarn、pip、cargo、dart、pub、mvn、gradle、cmake、ninja、make、msbuild、ccache 等配套工具；可为每个 provider 手动添加检测目录。
- **安装、升级与卸载**：从官方源获取版本列表与发行包，校验 SHA-256 / SHA-512 后原子安装到 Lambda 托管目录；支持一键升级与卸载。
- **转入托管**：可将外部安装的工具链复制到 Lambda 托管目录并登记为托管安装（CLI `lambda adopt` 或桌面端工具链详情页），可选删除原目录并自动激活；支持 Go、Rust（仅 rustup 工具链）、Node.js、Java、Python、uv、Flutter、.NET、Maven、Gradle、CMake、vcpkg、Git、GitHub CLI 与 Git LFS。
- **激活与停用**：以可逆方式管理用户级 PATH 与环境变量，修改前自动备份。
- **手动方案**：需要系统包管理器或提权的操作只生成命令指导，由你自行执行。
- **计划先行**：每次变更都先生成方案（步骤、影响范围、预计占用、风险与警告），确认后执行并校验。

### 镜像与配置管理
- 自动发现并编辑 npm、pnpm、pip、Cargo、Rustup、Go、Maven、Gradle、NuGet、uv 配置，以及通过用户环境变量生效的 pub / Flutter 镜像配置。
- 工具链详情页可直接配置并迁移各生态常用目录与环境变量（如 `CARGO_HOME`、`RUSTUP_HOME`、`PIP_CACHE_DIR`、`UV_CACHE_DIR`、`PUB_CACHE`、`NUGET_PACKAGES` 等）。
- 内置 npmmirror、rsproxy、goproxy.cn、阿里云 Maven、清华 PyPI（含 uv）、华为云 NuGet、Flutter 中国社区镜像、清华 TUNA、上海交大、中科大 pub 镜像等常用预设，支持自定义值与连通性测试。
- 保留注释、未知字段与行尾风格；写入前自动生成快照，可随时恢复。
- 支持配置 JSON 导出与导入，默认隐藏敏感字段。

### 依赖与存储管理
- 扫描 Go、npm、Cargo、Maven、Gradle、pub、uv、pip 缓存、全局包与工作区项目产物的磁盘占用。
- 清理默认移入可恢复的隔离区，永久删除需显式确认。
- 支持 Go、Rust、Node.js、Java、Python、uv、Flutter、.NET 常用目录迁移，并同步更新工具配置或当前用户环境变量。
- 缓存统计结果在有效期内复用，桌面端启动后在后台定期刷新，也可手动重新扫描。

### 健康诊断与任务
- Doctor 检查 PATH、环境变量、激活状态、配置与检测异常，按严重程度汇总，并提供一键优化方案。
- 任务中心在后台执行所有变更操作，支持实时进度、日志、取消与持久化记录。

### 桌面端
- Wails v3 原生窗口，支持深浅色主题与自定义标题栏。
- 界面支持简体中文与 English，可跟随系统或手动切换。
- 工具链、配置页提供搜索、方向键导航与同生态相关工具跳转。
- 设置页按「工作区 / 数据目录 / 检测目录 / 外观与关于」分标签，集中管理数据目录迁移、手动检测目录、语言与更新。
- **自动更新**：启动后及定期检查 GitHub Releases，在侧边栏状态区提示新版本；支持代理与 GitHub 镜像下载、SHA-256 校验、替换应用文件后自动重启，并展示更新说明。

### 命令行
- 覆盖桌面端全部能力，支持 `--json`、`--dry-run`、`--yes` 等参数，适合脚本与自动化。
- 与桌面端共享状态文件，可交替使用，命令详见 [docs/CLI.md](docs/CLI.md)。

## 支持的工具链

| Provider | 检测 | 版本列表/安装/升级/卸载 | 配置管理 | 存储与清理 | 全局包 | 诊断 |
| --- | --- | --- | --- | --- | --- | --- |
| **Go** (`go`) | ✅ PATH、`GOROOT`、常见位置、Lambda 托管 | ✅ go.dev/dl，托管安装 + 激活 | ✅ `go env`（GOPROXY/GOSUMDB/GOPRIVATE/GOPATH/GOBIN/GOCACHE/GOMODCACHE） | ✅ 模块缓存、构建缓存（可迁移）、GOBIN 工具 | —（GOBIN 工具在存储页展示） | ✅ |
| **Rust** (`rust`) | ✅ PATH、`~/.cargo`、`rustup`、`RUSTUP_HOME`、Lambda 托管 | ✅ rustup 稳定通道，管理 rustup/cargo 目录 | ✅ `config.toml` 镜像与 `rustup/settings.toml` 默认工具链 | ✅ registry/git/bin 缓存、Cargo/Rustup 主目录（可迁移） | ✅ `cargo install` 全局工具卸载/升级 | ✅ |
| **Node.js** (`node`) | ✅ PATH、nvm/fnm/volta 常见位置、Lambda 托管；npm/pnpm/yarn | ✅ nodejs.org/dist（含 LTS），托管安装 | ✅ `.npmrc`（registry/proxy/prefix/cache）与 pnpm 配置（registry） | ✅ npm 缓存与全局目录（可迁移）、pnpm/yarn 缓存 | ✅ `npm ls -g`、通过 npm 卸载/升级 | ✅ |
| **Java** (`java`) | ✅ PATH、`JAVA_HOME`、常见安装目录、SDKMAN、jabba、Lambda 托管；mvn/gradle | ✅ Adoptium Temurin API | ✅ Maven `settings.xml` 镜像与 `localRepository` | ✅ `~/.m2/repository`（可迁移，支持自定义 `localRepository`）、`~/.gradle/caches` | —（由 Maven/Gradle 管理） | ✅ |
| **Python** (`python`) | ✅ PATH、`PYTHONHOME`、pyenv/asdf/uv/conda 常见位置、常见安装目录、Lambda 托管；pip | ✅ python-build-standalone（GitHub Releases，含 3.x 稳定版/预发布版） | ✅ pip 配置（`pip.conf`/`pip.ini` 的 `index-url` 镜像）与详情页 `PIP_CACHE_DIR` | ✅ pip 缓存（可迁移） | ✅ `importlib.metadata` 列出 `pip` 全局包，通过 `pip install --upgrade` 升级、`pip uninstall` 卸载 | ✅（含 `PYTHONHOME` 校验与 pip 检查） |
| **uv** (`uv`) | ✅ PATH、`UV_INSTALL_DIR`、常见安装目录（pipx、cargo、Scoop、Homebrew 等）、Lambda 托管；uvx | ✅ astral-sh/uv GitHub Releases（按平台映射官方归档，校验 SHA-256） | ✅ `uv.toml` 镜像配置（`[[index]]` 默认索引与 `python-install-mirror`）与详情页 `UV_CACHE_DIR` | ✅ uv 缓存（可迁移） | ✅ `uv tool list --show-paths`，通过 `uv tool upgrade` 升级、`uv tool uninstall` 卸载 | ✅（含 `UV_INSTALL_DIR` 与 PATH 一致性检查） |
| **Flutter** (`flutter`) | ✅ PATH、`FLUTTER_ROOT`、FVM 常见位置、常见安装目录、Lambda 托管；内置 Dart SDK 与 pub | ✅ Flutter 官方发行索引 `releases_<platform>.json`（stable 通道，Windows/macOS `.zip`、Linux `.tar.xz`，SHA-256） | ✅ pub / Flutter 镜像配置（用户环境变量 `PUB_HOSTED_URL` / `FLUTTER_STORAGE_BASE_URL`，支持官方、Flutter 中国社区、清华、上海交大、中科大预设）与详情页 `PUB_CACHE` / `FLUTTER_ROOT` | ✅ pub 缓存（可迁移） | ✅ `dart pub global list`，通过 `dart pub global activate` 升级、`dart pub global deactivate` 卸载 | ✅（含 `FLUTTER_ROOT`、内置 Dart SDK、PATH 一致性检查） |
| **.NET** (`dotnet`) | ✅ PATH、`DOTNET_ROOT` / `DOTNET_ROOT(x86|X64|ARM64)`、`~/.dotnet`、常见安装目录、Lambda 托管；仅运行时安装也会列出 | ✅ 官方 `releases-index.json` 版本清单 + 安装包（SHA-512，含 LTS / 预览标签） | ✅ NuGet `NuGet.Config` 镜像（`nuget.org` 包源地址）与详情页 `NUGET_PACKAGES` / `NUGET_HTTP_CACHE_PATH` | ✅ NuGet 全局包与 HTTP 缓存（可迁移） | — | ✅（含 `DOTNET_ROOT` 校验与运行时/SDK 检查） |
| **C/C++** (`cpp`) | ✅ gcc/g++/clang/clang++/cl、vswhere 定位 MSVC；cmake/ninja/make/msbuild/ccache/vcpkg | ⚠️ 组件目标 + 手动方案（winget/brew/apt 等） | — | — | — | ✅ |
| **Apache Maven** (`maven`) | ✅ PATH、`MAVEN_HOME` / `M2_HOME`、SDKMAN、Homebrew、Program Files、Lambda 托管 | ✅ Maven Central 元数据 + Apache 官方发行包（SHA-512，主站失败时回退 archive） | —（镜像由 Java provider 的 `settings.xml` 管理） | — | — | ✅（含 JDK 依赖与激活一致性检查） |
| **Gradle** (`gradle`) | ✅ PATH、`GRADLE_HOME`、SDKMAN、Homebrew、Program Files、Lambda 托管 | ✅ services.gradle.org 版本清单 + 官方分发包（SHA-256） | ✅ `~/.gradle/init.d/lambda-repositories.gradle`（Maven Central 镜像重写） | — | — | ✅（含 JDK 依赖与激活一致性检查） |
| **CMake** (`cmake`) | ✅ PATH、Homebrew、Program Files、`/Applications/CMake.app`、`/usr`、`/usr/local`、Lambda 托管 | ✅ GitHub Release 标签 + 官方发行包（SHA-256） | — | — | — | ✅ |
| **vcpkg** (`vcpkg`) | ✅ PATH、`VCPKG_ROOT`、常见目录、Lambda 托管 | ✅ GitHub 标签与提交校验，浅克隆固定标签后运行官方 bootstrap（需要 git） | — | — | — | ✅ |
| **Git** (`git`) | ✅ PATH、Program Files / 用户目录、Scoop、Homebrew、Xcode CLT、`/usr`、`/usr/local`、Lambda 托管 | ✅ Windows：GitHub Release + Git for Windows MinGit 便携包（SHA-256）；Linux/macOS：系统包管理器手动方案 | — | — | — | ✅ |
| **GitHub CLI** (`gh`) | ✅ PATH、Program Files / 用户目录、Scoop、Homebrew、`/usr/local`、Lambda 托管 | ✅ GitHub Release 标签 + 官方发行包（SHA-256） | — | — | — | ✅ |
| **Git LFS** (`git-lfs`) | ✅ PATH、Program Files / 用户目录、Scoop、Homebrew、`/usr/local`、Lambda 托管 | ✅ GitHub Release 标签 + 官方发行包（SHA-256） | — | — | — | ✅ |

说明：

- C/C++ 工具链通常由系统包管理器或 Visual Studio Build Tools 管理，Lambda 不会自动提权或静默修改系统，提供组件目标与手动方案，并支持激活（PATH）与诊断；CMake 与 vcpkg 则作为独立构建工具直接由 Lambda 管理。
- Maven 与 Gradle 需要可用的 JDK；检测到安装但缺少 JDK 时，Doctor 会给出提示。Gradle 镜像通过在 `init.d` 写入受管初始化脚本实现，切换或删除镜像时会清理该脚本。
- pnpm 配置会按 `PNPM_CONFIG_HOME`（Windows 支持 `%VAR%` 展开）、`$XDG_CONFIG_HOME/pnpm` 与平台默认目录自动定位，在保留注释、认证条目与其他字段的前提下仅更新 `registry`；尚无配置文件时会根据 pnpm 版本选择写入 `rc`、`auth.ini` 或 `config.yaml`。
- pip 配置会按 `PIP_CONFIG_FILE`、`%APPDATA%\pip\pip.ini`（Windows）或 `$XDG_CONFIG_HOME/pip/pip.conf`、`~/.config/pip/pip.conf`、`~/.pip/pip.conf`（Unix）自动定位，仅同步各节的 `index-url`（缺失时写入 `[global]`）；NuGet 用户配置位于 `%APPDATA%\NuGet\NuGet.Config`（Windows）或 `~/.nuget/NuGet/NuGet.Config`（macOS/Linux），仅更新 `<packageSources>` 中 key 为 `nuget.org` 的包源，保留其他包源与注释。
- Windows 上的 Git 使用官方 Git for Windows MinGit 便携包（仅含 `cmd` 目录加入 PATH）；Linux/macOS 上的 Git、GitHub CLI、Git LFS 通常由系统包管理器维护，安装与升级会给出手动命令。GitHub CLI 与 Git LFS 的归档会规范化为 `<安装目录>/bin/<可执行文件>`，校验和分别取自官方 `checksums.txt` 与 clearsigned `sha256sums.asc`。
- macOS 上安装官方 `CMake.app` 时会展开 `CMake.app/Contents`，与 Linux/Windows 保持一致的 `<安装目录>/bin/cmake` 布局。
- Python 安装包来自 python-build-standalone（`install_only` 归档），仅将解释器所在目录加入 PATH；.NET 安装包来自官方发行清单，激活时同时写入 `DOTNET_ROOT` 并将可执行文件目录加入 PATH。
- uv 配置会按 `UV_CONFIG_FILE`（空设备路径表示禁用）、`%APPDATA%\uv\uv.toml`（Windows）或 `$XDG_CONFIG_HOME/uv/uv.toml`、`~/.config/uv/uv.toml`（Unix）定位，默认镜像写入 `[[index]]`（`name = "lambda-mirror"`、`default = true`），并保留注释与其他字段；设置 `UV_DEFAULT_INDEX` / `UV_INDEX_URL` / `UV_PYTHON_INSTALL_MIRROR` 环境变量时会提示其优先级更高。
- uv 安装包取自 astral-sh/uv GitHub Releases 对应平台归档（Windows `.zip`，Linux/macOS `.tar.gz`），优先使用 Release 资产中的 SHA-256 digest，缺失时回退到同名 `.sha256` 校验文件；无法取得有效校验值时拒绝安装。uv 缓存默认位于 `%LOCALAPPDATA%\uv\cache`（Windows）或 `$XDG_CACHE_HOME/uv`、`~/.cache/uv`（Unix），可通过 `UV_CACHE_DIR` 迁移。
- Flutter 检测仅读取 SDK 版本文件（不执行 `flutter --version`），Dart SDK 与 pub 随 Flutter SDK 一同提供；Linux 发行包为 `.tar.xz`。激活会将 SDK 的 `bin` 目录加入 PATH；pub 镜像配置通过用户环境变量生效，不修改系统级配置。
- 其他工具链或版本管理器（如 Deno）可通过 Provider SPI 扩展，见 [docs/PROVIDERS.md](docs/PROVIDERS.md)。

## 下载与运行

从 [GitHub Releases](https://github.com/jeanhua/lambda/releases) 下载对应平台的产物，并核对 `SHA256SUMS`：

- `lambda-<version>-<os>-<arch>.{zip|tar.gz}`：命令行工具
- `lambda-gui-<version>-<os>-<arch>.{zip|tar.gz}`：桌面端（提供 Windows amd64、Linux amd64、macOS arm64/amd64）

产物默认未签名，部分系统首次运行需要在系统设置中允许。桌面端内置中文/English 界面切换与自动更新，建议优先使用桌面端的分发版本。

```bash
lambda scan                        # 检测本机工具链
lambda doctor                      # 环境诊断
lambda install go 1.25.0 --activate
lambda config set go.env --preset goproxy.cn
lambda deps scan
lambda --help                      # 完整命令说明
```

## 数据目录

Lambda 的所有数据都位于用户级目录，可完全卸载或迁移：

| 平台 | 配置/状态 | 缓存 | 托管工具链 |
| --- | --- | --- | --- |
| Windows | `%APPDATA%\Lambda`、`%LOCALAPPDATA%\Lambda` | `%LOCALAPPDATA%\Lambda\cache` | `%LOCALAPPDATA%\Lambda\toolchains` |
| macOS | `~/Library/Application Support/Lambda` | `~/Library/Caches/Lambda` | `~/Library/Application Support/Lambda/toolchains` |
| Linux | `$XDG_CONFIG_HOME/lambda`、`$XDG_DATA_HOME/lambda` | `$XDG_CACHE_HOME/lambda` | `$XDG_DATA_HOME/lambda/toolchains` |

- 设置 `LAMBDA_HOME=<目录>` 进入便携模式，配置、数据与缓存分别写入 `<目录>/{config,data,cache}`。
- 非便携模式下可在桌面端「设置 → 数据目录」或 `lambda settings data-dir` 中修改数据目录并迁移现有数据。
- 未配置环境变量时，可在桌面端「设置 → 检测目录」或 `lambda settings scan-dir` 中为各工具链添加额外检测目录。
- 可在桌面端「设置 → 数据清空」或 `lambda settings clear-data` 中按类别预览并清空任务记录、配置快照、隔离区、下载缓存与本地设置；受管工具链与激活环境不受影响。
- 状态文件为 `<DataDir>/state.json`；任务、配置快照、隔离区与环境修改备份分别位于 `<DataDir>/` 下的 `tasks/`、`snapshots/config/`、`quarantine/`、`env-backups/`。

## 文档

- [命令行使用手册](docs/CLI.md)
- [架构说明](docs/ARCHITECTURE.md)
- [Provider 开发指南](docs/PROVIDERS.md)
- [开发指南](docs/DEVELOPMENT.md)
- [发布流程](docs/RELEASING.md)
- [参与贡献](CONTRIBUTING.md) · [更新日志](CHANGELOG.md) · [安全策略](SECURITY.md)

## 许可证

[Apache License 2.0](LICENSE) © 2026 jeanhua。第三方组件声明见 [NOTICE](NOTICE)。
