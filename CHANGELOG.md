# Changelog

本文件记录 Lambda 的所有重要变更。

格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循
[语义化版本](https://semver.org/lang/zh-CN/)。发布时，`release.yml` 会从本文件中
提取对应版本的条目作为 GitHub Release 说明，因此请保持标题格式为 `## [x.y.z] - YYYY-MM-DD`。

## [Unreleased]

### 计划中
- 更多工具链适配器（如 Python、.NET、Deno/Bun）。
- Cargo 缓存目录迁移与更多包管理器的全局包操作。

## [0.1.0] - 2026-12-19

首个公开版本。Lambda 是一个模块化、可扩展的本地工具链管理器，提供 Wails v3 桌面端与命令行工具，两者共享同一套核心引擎。

### 新增

#### 工具链检测与管理
- 一键并行检测本机工具链：Go、Rust、Node.js（npm）、Java、C/C++，以及 cmake、ninja、make、mvn、gradle、msbuild、ccache 等配套工具。
- 统一展示每个工具链的安装位置、版本、来源（PATH / Lambda 托管 / 其他）与检测问题。
- 安装、升级、卸载流程采用「计划 → 预览 → 应用 → 校验」模型：检测与计划阶段严格只读，所有变更先生成可审阅的计划。
- 版本列表来自官方源（go.dev/dl、nodejs.org/dist、Adoptium API、rustup 稳定通道清单等），下载后校验 SHA-256 并原子解压到 Lambda 托管目录。
- 全局工具包管理：列出并卸载/升级 npm 全局包与 Cargo 全局工具（cargo install 列表），通过原生包管理器命令执行，从不直接删除全局包目录。
- 激活与停用：通过可逆方式管理用户级 PATH 与环境变量（Windows 注册表 + 广播，Unix 写入受管 env 脚本与带标记的 shell 配置块），修改前自动备份，切换或停用时清理过期条目。
- 支持手动方案（manual plan）：对需要系统包管理器或提权的安装/卸载操作，只展示命令而不自动执行，Lambda 从不自动提权。

#### 镜像与配置管理
- 动态配置目录：npm（`.npmrc`）、Cargo（`config.toml`）、Go（`go env`）、Maven（`settings.xml`），按工具链可用性自动发现。
- 内置常用镜像预设（npmmirror、rsproxy、goproxy.cn、阿里云 Maven 等），支持自定义值与预设组合。
- 编辑时保留注释、未知字段与行尾风格；写入前自动生成配置快照，可在界面中查看并一键回滚。
- 镜像连通性测试（HTTP 探测，展示状态码与延迟）。
- 配置导出与导入：迁机时可导出为 JSON，默认隐藏敏感字段（如访问令牌），导入时按目标合并并跳过本机不存在的项。

#### 依赖与存储管理
- 扫描并统计缓存、工具与项目产物的磁盘占用（Go 模块/构建缓存与 GOBIN 工具、npm 缓存、Cargo 注册表、Maven/Gradle 缓存等），以及全局包体积。
- 项目产物扫描仅限用户显式添加的工作区目录（识别 `node_modules`、Rust `target`、Java `target`、CMake `build` 等）。
- 安全清理：默认移入 Lambda 隔离区（可恢复）；永久删除需要显式确认并标记为破坏性操作；受保护路径与 Lambda 自身目录拒绝清理。
- 缓存迁移：支持 Go 模块缓存/构建缓存（更新 `go env`）与 npm 缓存（更新 `.npmrc`），复制到新位置并校验、可回滚，按需删除旧目录。
- 隔离区管理：查看、恢复或彻底清除已隔离内容。

#### 诊断、任务与界面
- 环境诊断（Doctor）：汇总检测错误、工具链问题、激活状态不一致、工作区路径有效性等，并按严重程度统计。
- 任务中心：所有变更操作在后台任务中执行，支持实时进度、日志、取消，任务记录与日志持久化保存。
- 桌面端：基于 Wails v3 的原生窗口，纯 HTML/CSS/ES 模块前端，无前端框架、无 Node 依赖；中文优先，支持深色/浅色主题；Windows 构建内嵌应用图标、DPI 感知清单与版本资源。
- 命令行：`lambda` 提供完整功能（scan、install、upgrade、uninstall、config、deps、doctor、task 等），支持 `--json` 便于脚本集成。
- 桌面端与命令行共享同一状态文件与引擎，可交替使用。

### 工程与发布
- 模块化 Provider SPI：新增工具链只需实现 `internal/core` 中的接口并注册到 `internal/providers/all`。
- 使用最小化发布构建参数：CLI 使用 `-trimpath -ldflags="-s -w -X ..."`；GUI 使用 Wails 生产标签、无调试工具并启用 Windows GUI 子系统。
- 提供 Makefile、跨平台 GitHub Actions 持续集成（推送/PR 自动测试与构建）以及标签触发的发布流水线（校验 CHANGELOG、构建产物、生成 SHA-256 校验和与来源证明、创建 GitHub Release）。
- 使用 Apache License 2.0 开源。

[Unreleased]: https://github.com/jeanhua/lambda/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/jeanhua/lambda/releases/tag/v0.1.0
