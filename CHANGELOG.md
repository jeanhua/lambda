# Changelog

本文件记录 Lambda 的所有重要变更。

格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循
[语义化版本](https://semver.org/lang/zh-CN/)。发布时，`release.yml` 会从本文件中
提取对应版本的条目作为 GitHub Release 说明，因此请保持标题格式为 `## [x.y.z] - YYYY-MM-DD`。

**只记录未发布版本和上一版本的区别，本版本的多次修改只记录新增内容，不记录本次版本引入的多次修改**

## [Unreleased]

## [0.8.0] - 2026-12-22

### 新增
- 依赖与空间页面的全局包列表支持多选批量升级/卸载、按包管理器分组折叠、关键词搜索以及整卡折叠。
- 其他界面美化。

### 优化
- 优化「依赖与空间」扫描速度：并发枚举各工具链存储位置与全局包、并发测量存储位置与全局包目录，并并行遍历目录树与工作区根目录。
- 依赖与空间页面中的路径列支持截断显示（保留根路径前缀与末尾段），鼠标悬停可查看完整路径。

## [0.7.0] - 2026-12-21

### 新增
- Python provider 支持 `pip` 全局包管理：列出已安装的全局包及可更新状态，并通过 `pip install --upgrade` / `pip uninstall` 升级与卸载。
- 新增 `core.PackageManager` 能力在 Python provider 上的实现，支持从托管、PATH 与已激活运行时中发现 Python 并读取其全局包。

### 优化
- 优化「依赖与空间」页面样式：概览改为统计卡片，存储位置与全局包按类别分组展示，补充分类图标、Provider 标识、包管理器筛选与扫描耗时信息。

## [0.6.0] - 2026-12-21

### 修复
- 修复激活的安装目录已存在于 PATH 时未被前置到最前的问题。
- 修复切换激活工具链时旧选择所在的 PATH 项被整项移除、导致其他已安装版本在刷新检测后消失、重启应用才恢复的问题。

## [0.5.0] - 2026-12-21

### 新增
- 桌面端「设置 → 数据清空」支持按类别预览并清空任务记录、配置快照、隔离区、下载缓存与本地设置，命令行新增 `lambda settings clear-data`。
- 桌面端设置页将「外观」与「关于」拆分为独立页签。

### 修复
- 修复 Windows 下激活工具链后进程内 PATH 覆盖丢失系统级 PATH 项，导致其他工具链（如 Go、Flutter）和未被选中的编译器/构建工具在重启应用前无法检测的问题。
- 修复任务记录中的方案未保存，重启应用后无法再次查看历史方案的问题。

## [0.4.0] - 2026-12-20

### 新增
- 支持将外部安装的工具链转入 Lambda 托管。

### 修复
- 修复激活工具链后健康诊断仍提示「已激活安装不在当前进程 PATH 中」的问题。
- 优化桌面端窗口拖动调整大小时的黑屏闪烁。

## [0.3.0] - 2026-12-20

### 修复
- 修复版本更新下载进度框闪烁

### 新增
- Release Notes 渲染 Markdown
- 新增 uv 工具链支持

## [0.2.0] - 2026-12-20

### 新增
- 安装方案支持自定义安装目录，桌面端可选择目录，命令行新增 `--install-root` 参数。
- 支持卸载工具链：Lambda 托管的安装自动卸载，非托管安装生成手动卸载指引。
- 工具链详情页支持配置并迁移各生态常用目录与环境变量（Go、Rust、Node.js、Java、Python、Flutter、.NET）。
- 镜像配置新增 pip（`pip.config`，`index-url`，支持清华、阿里云、中科大、腾讯云、华为云预设）与 NuGet（`nuget.config`，`nuget.org` 包源，支持华为云、腾讯云、阿里云预设），保留原有注释与其他配置并支持连通性测试。
- 新增 Flutter 工具链支持：检测 Flutter SDK、内置 Dart SDK 与 pub（只读解析 SDK 版本文件，支持 `FLUTTER_ROOT`、FVM 常见位置与手动检测目录），从 Flutter 官方发行索引安装、升级和卸载 stable 版本（Windows/macOS `.zip`、Linux `.tar.xz`，校验 SHA-256）。
- 新增 pub 配置与管理：`pub.mirror` 镜像配置（用户环境变量 `PUB_HOSTED_URL` / `FLUTTER_STORAGE_BASE_URL`，支持官方、Flutter 中国社区、清华 TUNA、上海交大、中科大预设）、pub 缓存存储与迁移（`PUB_CACHE`）、全局 pub 包升级/卸载以及 Flutter/Dart 环境诊断。
- 新增 `.tar.xz` / `.txz` 归档解压支持（新增依赖 `github.com/ulikunitz/xz`，已更新 `NOTICE`）。

### 修复
- 修复 .NET 发行元数据改用 `sdks` 数组与 `sdk` 对象后导致生成安装方案失败的问题。
- 修复弹出文字提示框挡住导航栏按钮问题。
- 修复将 Windows 应用执行别名目录（`%LOCALAPPDATA%\Microsoft\WindowsApps`）误判为 Python 安装并生成递归删除整个 WindowsApps 目录命令的问题；卸载校验与自定义安装目录现在也会拒绝 WindowsApps 等系统共享目录。

## [0.1.0] - 2026-12-19

首个公开版本：模块化、可扩展的本地工具链管理器，提供 Wails v3 桌面端与命令行工具，两者共享同一套核心引擎与状态。

### 新增

#### 工具链管理
- 并行检测 Go、Rust、Node.js、Java、Python、.NET 工具链，以及 Maven、Gradle、CMake、vcpkg、Git、GitHub CLI、Git LFS 和 npm、pnpm、yarn、pip、cargo、mvn、gradle、cmake、ninja、make、msbuild、ccache 等配套工具。
- 安装、升级与卸载覆盖 Go、Rust、Node.js、Java、Python、.NET、Maven、Gradle、CMake、vcpkg，以及 Windows 上的 Git 与各平台的 GitHub CLI、Git LFS；版本列表与发行包来自官方源，下载后校验 SHA-256 / SHA-512 并原子安装到 Lambda 托管目录。
- Python 支持 PATH、`PYTHONHOME`、pyenv/asdf/uv/conda 等常见位置检测，使用 python-build-standalone 发行包，并提供 pip 缓存清理与诊断。
- .NET 支持 SDK 与运行时检测、`DOTNET_ROOT` 校验，版本解析自官方发行清单，激活时同时配置 PATH 与 `DOTNET_ROOT`，并清理 NuGet 缓存。
- 每个 provider 支持手动指定额外检测目录（`lambda settings scan-dir` 与桌面端设置页），未配置环境变量时也能发现工具链。
- 支持修改数据目录并迁移现有数据（`lambda settings data-dir` 与桌面端设置页）：复制数据、重映射状态与托管安装 ID、更新激活环境变量，可选保留或删除旧目录，失败时自动回滚。
- 工具链激活与停用以可逆方式管理用户级 PATH 与环境变量。
- 需要系统包管理器或提权的操作生成为手动方案，只展示命令。
- 所有变更遵循「计划 → 预览 → 应用 → 校验」流程，先审阅后执行。
- 网络请求自动适配系统代理（Windows / macOS），带超时与重试；GitHub 请求失败时切换至 gh-proxy 镜像（默认 `https://gh-proxy.com`，`LAMBDA_GITHUB_PROXY` 可覆盖或设为 `off` 关闭）。
- 支持查看、升级与卸载 npm 全局包和 Cargo 全局工具。

#### 镜像与配置管理
- 自动发现 npm、pnpm、Cargo、Go、Maven、Gradle 配置并支持编辑。
- 内置 npmmirror、rsproxy、goproxy.cn、阿里云 Maven 等常用镜像预设，支持自定义镜像与连通性测试。
- 编辑配置时保留注释、未知字段与行尾风格，写入前自动生成快照，可随时恢复。
- 支持配置 JSON 导出与导入，默认隐藏敏感字段。

#### 依赖与存储管理
- 扫描缓存、全局包与工作区项目产物的磁盘占用，仅扫描用户添加的工作区目录。
- 清理默认移入可恢复的隔离区，永久删除需显式确认；支持查看、恢复与彻底清除隔离区内容。
- 支持 Go 与 npm 缓存迁移，并同步更新对应配置。
- 缓存统计结果在有效期内复用，桌面端启动后在后台定期刷新，也可手动重新扫描。

#### 诊断与任务
- 环境诊断（Doctor）按严重程度汇总检测错误、工具链问题与环境异常，并提供一键优化方案。
- 任务中心在后台执行变更操作，提供实时进度、日志、取消与持久化记录。

#### 桌面端与命令行
- 基于 Wails v3 的桌面端，支持深浅色主题与自定义标题栏。
- 界面支持简体中文与 English，可跟随系统或手动切换。
- 工具链与配置页支持搜索、方向键导航，以及同生态相关工具跳转。
- 设置页按「工作区 / 数据目录 / 检测目录 / 外观与关于」分标签，集中管理数据目录迁移、手动检测目录、语言与更新。
- 自动更新：启动后及每 6 小时检查 GitHub Releases，在侧边栏状态区提示新版本；支持代理与镜像下载、SHA-256 校验、替换应用文件后自动重启，并展示版本更新说明。
- 提供 `lambda` 命令行工具，覆盖全部功能并支持 `--json` 输出；桌面端与命令行共享状态，可交替使用。

### 修复
- 修复取消原生目录、文件或保存对话框时误报错误的问题。

### 工程与发布
- 模块化 Provider SPI，新增工具链只需实现接口并注册。
- 使用最小化发布构建参数，提供跨平台 CI、标签触发的发布流水线与产物校验和。
- 前端为无框架的静态 HTML/CSS/ES 模块，不依赖 Node.js 或打包工具。
- 提供中英文 README，开发与发布说明独立成文档。
- 使用 Apache License 2.0 开源。
