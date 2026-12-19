# Changelog

本文件记录 Lambda 的所有重要变更。

格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循
[语义化版本](https://semver.org/lang/zh-CN/)。发布时，`release.yml` 会从本文件中
提取对应版本的条目作为 GitHub Release 说明，因此请保持标题格式为 `## [x.y.z] - YYYY-MM-DD`。

**只记录未发布版本和上一版本的区别，本版本的多次修改只记录新增内容，不记录本次版本引入的多次修改**

## [Unreleased]

首个公开版本。Lambda 是一个模块化、可扩展的本地工具链管理器，提供 Wails v3 桌面端与命令行工具，两者共享同一套核心引擎。

### 新增

#### 工具链检测与管理
- 一键并行检测 Go、Rust、Node.js、Java、C/C++、Python、.NET 及 cmake、ninja、make、mvn、gradle、vcpkg、msbuild、ccache、git、pip 等工具链与配套工具。
- 支持 Apache Maven、Gradle、CMake、vcpkg、Python、.NET 的检测、版本列表、安装、升级、卸载与诊断。
- 新增 Python provider：支持 Python 3.x 检测（PATH、`PYTHONHOME`、pyenv/asdf/uv/conda 等）、python-build-standalone 安装/升级/卸载、激活（PATH）、pip 缓存清理与诊断。
- 新增 .NET provider：支持 SDK/运行时检测（PATH、`DOTNET_ROOT` 及架构变量、`~/.dotnet` 等）、官方发行清单版本解析与安装/升级/卸载、激活（PATH + `DOTNET_ROOT`）、NuGet 缓存清理与诊断。
- 支持为每个 provider 手动指定额外检测目录（`lambda settings scan-dir` 与桌面端设置页），未设置环境变量时也能发现工具链。
- 支持修改 Lambda 数据目录并迁移现有数据（`lambda settings data-dir` 与桌面端设置页）：复制数据、重映射状态/托管安装 ID、更新激活环境变量，支持保留或删除旧目录，失败自动回滚。
- 工具链页提供按类别分组的可搜索侧边栏，概览页按类别展示提供者状态与相关工具。
- 统一展示工具链的安装位置、版本、来源与检测问题。
- 安装、升级、卸载采用「计划 → 预览 → 应用 → 校验」流程，所有变更先审阅再执行。
- 从官方源获取版本列表，下载后校验哈希并原子安装到 Lambda 托管目录。
- 网络请求自动支持系统代理，兼容 Windows 与 macOS 代理设置。
- 支持查看、升级与卸载 npm 全局包及 Cargo 全局工具。
- 支持以可逆方式激活或停用工具链（管理用户级 PATH 与环境变量）。
- 对需要系统包管理器或提权的操作提供手动方案，只展示命令不自动执行。

#### 镜像与配置管理
- 自动发现 npm、pnpm、Cargo、Go、Maven、Gradle 的配置目录并支持编辑。
- 内置常用镜像预设（npmmirror、rsproxy、goproxy.cn、阿里云 Maven 等），支持自定义镜像。
- 编辑配置时保留注释、未知字段与行尾风格，并在写入前自动生成快照供回滚。
- 支持镜像连通性测试。
- 支持配置的 JSON 导出与导入，默认隐藏敏感字段。

#### 依赖与存储管理
- 扫描缓存、工具与项目产物的磁盘占用。
- 仅扫描用户添加的工作区目录以识别项目产物。
- 清理默认移入可恢复的隔离区，永久删除需显式确认。
- 支持 Go 与 npm 缓存的迁移并更新对应配置。
- 支持查看、恢复与彻底清除隔离区内容。

#### 诊断、任务与界面
- 环境诊断（Doctor）按严重程度汇总检测错误、工具链问题与环境异常。
- 任务中心在后台执行所有变更操作，支持实时进度、日志、取消与持久化记录。
- 提供基于 Wails v3 的桌面端界面，支持跟随系统及手动切换深浅色主题。
- 桌面端支持工具链与配置搜索、方向键导航及相关工具跳转。
- 桌面端设置页新增数据目录迁移与各 provider 手动检测目录管理。
- 命令行提供 `lambda` 全功能命令并支持 `--json` 输出。
- 桌面端与命令行共享同一状态文件与引擎，可交替使用。

### 工程与发布
- 模块化 Provider SPI，新增工具链只需实现接口并注册。
- 使用最小化发布构建参数并提供跨平台 CI 与标签触发的发布流水线。
- 使用 Apache License 2.0 开源。
