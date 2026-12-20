# 架构说明

Lambda 由「共享核心 + 两个前端（CLI / Wails 桌面端）」构成。所有业务逻辑位于 `internal/`，CLI 与桌面端只负责参数解析、展示与交互。

```text
cmd/lambda (Cobra)          cmd/lambda-gui (Wails v3 + 静态前端)
        \                         /
         \                       /
          internal/cli      internal/gui service (在 cmd/lambda-gui 中)
                   \         /
                    internal/app   ← 装配：Paths、Store、Runtime、Registry、Engine
                            |
                        internal/engine
         ┌──────────────┬───────┴────────┬───────────────┬──────────────┐
   detection/plans   activation      config          deps/quarantine   doctor/tasks
         │              │               │               │               │
         └──────────────┴───────┬───────┴───────────────┴───────────────┘
                                │
                     internal/core (Provider SPI + Registry + Runtime)
                                │
            internal/providers/{golang,rust,node,java,python,uv,flutter,dotnet,cpp,buildtools,gittools}  →  internal/providers/all
```

支撑包：

- `internal/domain`：所有可序列化 DTO 与常量（Plan、Task、Config、Storage、Doctor 等）。
- `internal/planner`：`Plan`（可序列化元数据 + 内存中的 `Apply` 闭包）与 `Reporter`。
- `internal/config`：配置目标抽象 `Target`、预设合并 `MergePreset`、文件编辑器（INI 风格行编辑、pip 分节 INI、YAML 顶层标量、Cargo TOML 镜像、Maven / NuGet XML、Gradle 初始化脚本、`go env` 命令封装）、HTTP 连通性测试。
- `internal/fetch`：带大小上限的 HTTP GET、SHA-256 / SHA-512 校验下载、安全归档解压（zip / tar / tar.gz / tar.xz / txz）。
- `internal/fsutil`：原子写入、递归复制（保留权限与符号链接）、目录测量、只读安全删除。
- `internal/platform`：路径解析（`LAMBDA_HOME` / `LAMBDA_USER_HOME`）、子进程执行（Windows `.cmd` 处理）、HTTP 代理发现（代理环境变量优先，其次 Windows 注册表 Internet Settings / macOS `scutil --proxy` 系统代理，回环地址直连）、用户环境修改（Windows 注册表 / Unix shell 配置块）。
- `internal/store`：`state.json` 持久化（原子写入、并发安全、深拷贝快照）与配置快照存储（`index.json` + `.bak` 文件）。
- `internal/update`：桌面端自更新（版本解析与比较、GitHub Releases 检查、`SHA256SUMS` 校验、下载/解压/替换可执行文件与重启启动新进程），由 `cmd/lambda-gui` 驱动。

## 核心概念

### Provider SPI（`internal/core`）

- `Provider`：必需接口，提供元信息 `Info()` 与只读检测 `Detect()`。
- 可选能力接口：`VersionLister`、`Installer`、`Adopter`、`ConfigSource`、`StorageSource`、`PackageManager`、`Diagnoser`。注册表根据接口实现情况自动计算能力列表，供 CLI/GUI 展示与启用相应功能。
- Provider 只依赖 `core.Runtime`（路径、执行器、HTTP 客户端、环境变量查询、下载锁、时钟）与 `internal/{domain,config,planner,fetch,fsutil,adopt}`，不直接访问引擎或全局状态。
- `core.Runtime.Getenv(key)` 优先级：显式覆盖（`overrides`）> 当前选中安装的激活环境 > 进程环境变量。这样在安装/激活后无需重启 Lambda 即可让 provider 解析到新的工具路径。
- `internal/providers/all` 是唯一的聚合注册点：`all.Register(reg)` 注册全部内置 provider。新增 provider 只需在此追加一行。

### Runtime 与路径

`platform.ResolvePaths()` 计算所有目录（配置、数据、缓存、托管工具链、下载、快照、隔离区、任务、状态文件等）：

- 默认使用各平台的用户级目录（见 README）。
- 非便携模式下可通过引导配置 `<ConfigDir>/config.json` 的 `dataDir` 覆盖数据目录（CLI `lambda settings data-dir` 与桌面端设置页生成迁移方案；迁移会复制数据、重映射状态中的路径/安装 ID、更新激活环境变量并原子写入 `config.json`，失败回滚）。
- 设置 `LAMBDA_HOME` 进入便携/隔离模式：`<root>/{config,data,cache}`（数据目录固定，不允许修改）。
- `LAMBDA_USER_HOME` 覆盖「用户主目录」（测试与沙箱用）。
- 每个 provider 可通过 `Settings.ScanDirs`（`rt.ScanDirs(id)`）接收用户手动指定的额外检测目录，`Engine.SetScanDirs` 负责校验、去重、持久化；`Doctor` 会对无效目录给出警告。

托管安装统一位于 `<DataDir>/toolchains/<provider>/...`；下载缓存位于 `<CacheDir>/downloads`。

### Plan → Preview → Apply → Verify

- 每个修改操作由引擎方法 `PlanXxx` 返回可序列化的 `domain.Plan`（标题、摘要、步骤、警告、是否破坏性、预计磁盘占用、手动命令等），同时在引擎内存中以 plan ID 保存可执行的 `*planner.Plan`。
- `Plan` 结构包含可序列化字段以及不导出的执行元数据：`Apply` 闭包、`Target`、`ActivateAfter`、`SnapshotPaths`、`SnapshotTargetID`、`SnapshotReason`。
- 引擎 `registerPlan` 会补全 ID/时间、在需要时追加「激活」步骤与「需要重启终端/应用」提示；如果激活信息不可用则禁用激活并给出警告。
- **手动方案**（`ManualPlan`）：`Manual=true`，只记录命令；`Engine.Apply` 直接返回 `planner.ErrManualAction`，绝不执行。CLI 以退出码 0 打印命令；GUI 展示为只读步骤。
- `Apply` 是异步的：创建任务并立即返回 `domain.Task`；`ApplyAndWait` 阻塞直到任务完成（CLI 使用）。CLI/GUI 都通过 plan ID 应用。
- 计划内存中有上限（保留最近 100 个）；进程重启后旧 plan ID 失效，需要重新生成。
- `Engine.PublishPlan` 允许外部构建的 `*planner.Plan`（如桌面端自更新计划）注册进同一计划表，从而复用任务、进度与日志生命周期。

### 任务与事件

- `TaskManager` 将每个任务持久化为 `<TasksDir>/<task-id>.json`，日志追加到 `<task-id>.log`，并在状态/进度/日志变化时触发 `domain.TaskEvent`。
- 任务 ID 形如 `task-YYYYMMDD-HHMMSS-xxxxxx`。状态：`pending`、`running`、`succeeded`、`failed`、`canceled`。
- `Engine.OnTaskEvent` 注册监听器：CLI 用它把进度/日志打印到 stderr；GUI 在服务层注册并把事件转发为 Wails 自定义事件 `lambda:task`（另有 `lambda:deps` 与 `lambda:update` 分别广播存储统计与更新检查结果）。
- 取消通过 `context.CancelFunc` 实现；只能取消当前进程中仍在运行的任务。
- 引擎在 `executePlan` 中先用 `Snapshots.Create` 为 `SnapshotPaths` 创建快照，再运行 `plan.Apply`；成功后若有 `ActivateAfter` 则调用通用激活逻辑。

### 检测与更新检查

- `Engine.Scan` 并行调用所有（或指定）provider 的 `Detect`，每个调用有超时与 panic 恢复；随后 `finalizeDetection` 统一补全 `Provider`、`ActiveID`、`Selected`（来自状态中的选择）并检查「已选中但未检测到」的问题。
- `Engine.ScanProvider`/`Versions`/`List` 提供单 provider 操作；`PlanInstall`/`PlanUpgrade`/`PlanUninstall` 生成方案。`PlanUninstall` 拒绝卸载当前激活的安装，并要求仅卸载 Lambda 托管安装（除非 provider 给出 `Manual` 方案），标记为破坏性。
- `CheckUpdates` 并行查询 `ListVersions`，对比当前激活/选中安装版本，输出可用更新及目标版本（Java 优先 LTS）。

### 激活（通用逻辑）

激活逻辑不包含任何 provider 特例（`internal/engine/activation.go`）：

1. 根据状态中的 `Selections`（provider → 选中安装）计算环境更新：
   - `PathPrepend`：各选中安装的 `Activation.PathDirs`（去重、按 provider 顺序）；
   - `Set`：各选中安装的 `Activation.Env`；
   - `Unset`：上一次激活记录中已不存在于新环境的键；
   - `PreviousPath`：上一次激活记录的 `PathPrefix`（先移除再前置，避免残留旧路径）。
2. `PlanActivate` 生成方案（替换旧 PATH、前置新 PATH、设置/清除环境变量、备份说明），并记录冲突检查所需的期望值（`PathPrefix` 与 provider 选择 ID）。
3. 应用时在 `activationMu` 下重新校验状态与生成方案时一致（检测外部修改导致的冲突），调用 `platform.EnvApplier.Apply`，再持久化 `Selections` 与 `Activation` 状态并同步 `Runtime` 的选择/覆盖。
4. Windows 实现读写 `HKCU\Environment`（`REG_EXPAND_SZ` / `REG_SZ`），修改前写备份，完成后广播 `WM_SETTINGCHANGE`。Unix 实现写入 `<ConfigDir>/env.sh` 并在检测到的 shell rc 文件中维护带标记的配置块；停用时移除块与环境项。
5. 卸载激活安装被拒绝；`PlanDeactivate` 生成移除 PATH/环境变量的方案。

### 配置管理

- `ConfigSource` provider 返回 `[]*config.Target`；引擎 `configTargets` 去重并补齐 provider。
- `config.Target` 由 `Info`（字段 schema + 预设 + 说明）、`Read`、`PlanWrite`、`Test` 组成。字段类型包括 `text`、`url`、`bool`、`select`；`Sensitive` 字段在状态展示与导出中遮盖。
- `ConfigState` 合并默认值、当前值与来源，并匹配命中的预设。
- `PlanConfigSet` 校验字段/预设，合并预设与自定义值后调用 `PlanWrite`，并强制设置 `SnapshotTargetID`、缺省 `SnapshotPaths` 与 `SnapshotReason`。
- `PlanRestoreSnapshot` 读取快照元数据/内容：若快照记录文件当时不存在（`Missing`），恢复即删除当前文件；否则原子写回并保留权限。恢复前还会为当前文件再创建快照。
- 导出 `ConfigExport`：`schemaVersion=1`，默认清空敏感字段；`includeSecrets=true` 才保留。导入 `PlanConfigImport`：校验 schema ≤ 1；未知目标跳过并给出警告；未知字段忽略并警告；敏感字段在导入包中为空时保留本机值；对每个有变化的目标调用 `PlanWrite` 并合并为一个顺序执行的组合方案，每个子计划写入前分别创建快照。

### 依赖与存储管理

- `collectLocations` 汇总 provider 的 `StorageLocations` 与工作区扫描产物（ID 去重、规范化路径、更新 `Exists`）。工作区扫描仅在 `Settings.WorkspaceRoots` 下进行，跳过 `.git`/`.hg`/`.svn`/`.idea`/`.vscode`，不跟随符号链接，识别 `node_modules`、Cargo `target`（同级有 `Cargo.toml`）、Maven `target`（同级有 `pom.xml`）、CMake `build`（含 `CMakeCache.txt`）。
- `DepsScan` 并发（信号量 4）测量每个位置的占用与文件数，同时调用 `GlobalPackages` 并统计包体积（避免与已测位置重复计数），输出分类汇总。
- 统计结果由引擎缓存（默认 TTL 10 分钟）：GUI 进入页面调用 `DepsScanCached`（未过期直接复用），CLI `lambda deps scan` 始终全量扫描；`RefreshDepsCache` 强制重新统计。桌面端启动时运行 `StartDepsAutoRefresh` 立即并在后台每 5 分钟刷新一次，通过 `lambda:deps` 事件通知已打开的页面；任何成功应用的方案、工作区变更与数据目录迁移都会使缓存失效。
- 清理（`PlanCleanup`）：支持 `quarantine`（默认）与 `permanent`。执行前重新校验位置安全：
  - 拒绝根目录；拒绝等于或包含受保护目录（Home、Data、Config、Managed、Cache）的路径；拒绝位于 Managed/Data/Config 内的路径；项目产物必须位于某个工作区根目录内且不能等于根目录。
  - `quarantine` 将目录移动到 `<QuarantineDir>/<名称>-<随机>` 并写入 `index.json` 记录；`permanent` 使用 `fsutil.SafeRemoveAll` 永久删除并标记 `Destructive=true`。
- 隔离区：`ListQuarantine`、`PlanRestoreQuarantine`（原路径已存在则拒绝；移动回原位置并校验后移除记录）、`PlanPurgeQuarantine`（破坏性，校验隔离区内路径后永久删除）。
- 缓存迁移（`PlanRelocate`）：仅处理带有 `RelocateKind` 的可重定位位置；除 `LocationID` 外也支持通过 `Provider` + `EnvKey` 调用 provider 的可选 `RelocationResolver` 直接解析位置（Go、Rust、Node.js、Java、Python、uv、Flutter、.NET 的工具链详情页据此迁移常用目录，其中 `GOPATH` 等不在 `StorageLocations` 中以避免与嵌套缓存重复统计）：
  - `go.modcache` / `go.cache` / `go.gobin` / `go.gopath`：执行 `go env -w KEY=<dest>` 并回读 `go env KEY` 校验；若同名进程/用户环境变量覆盖了目标键，则同步更新当前用户环境变量（通过 `Runtime.UserEnv` 复用激活的备份、状态与环境覆盖流程，不修改系统级配置，`PATH` 与已激活工具链管理的键会被拒绝）；`GOPATH` 迁移会同步更新位于旧 `GOPATH` 内的 `GOMODCACHE`、`GOCACHE`、`GOBIN`；失败时恢复 `go env` 原值、回滚用户环境变量并清理新副本；
  - `npm.cache` / `npm.prefix`：编辑 `.npmrc` 的 `cache` 或 `prefix` 键，保留其他内容；写入前检测 `.npmrc` 是否在规划后被修改，校验回读内容；同名 `npm_config_*` 环境变量覆盖时拒绝迁移并提示先移除；
  - `maven.repository`：编辑用户 `~/.m2/settings.xml` 的 `localRepository`，保留镜像、注释与其他配置；写入前检测文件是否在规划后被修改，校验失败时恢复原配置并清理新副本；
  - `env:<ENV_KEY>`（Rust `CARGO_HOME`/`RUSTUP_HOME`、Python `PIP_CACHE_DIR`、uv `UV_CACHE_DIR`、Flutter `PUB_CACHE`、.NET `NUGET_PACKAGES`/`NUGET_HTTP_CACHE_PATH` 等）：通过 `applyRelocatedEnv` 设置当前用户环境变量，重映射已激活 provider 安装中位于旧目录的路径，并验证 `Runtime.Getenv`；与当前激活工具链提供的值冲突时拒绝迁移，失败时回滚选择与环境变量并清理新副本。
  - 复制流程：先复制到目标同级的临时目录（`.lambda-partial-*`），完成后原子重命名为目标；源目录可以是只读缓存（复制过程先写后恢复权限）。可选 `RemoveOld`（标记破坏性）仅在配置校验通过后删除旧目录，否则提示手动清理。
  - 目标路径必须为绝对路径、非根目录、不能与受保护路径重叠、不能位于 Lambda 自身目录内、不能与源目录互相包含、且目标必须不存在。
- Go 环境目标（`go.env`）除代理/校验外还包含 `GOPATH`、`GOBIN`、`GOCACHE`、`GOMODCACHE`；`GoEnvHooks` 提供运行时 `Getenv` 与 `UpdateUserEnv` 回调，用于展示环境变量覆盖并在写入时同步用户环境变量，校验失败同时回滚 `go env` 与用户环境变量。provider 的可选 `RelocationResolver` 接口与 `Runtime.EffectiveEnv` 用于让探测/迁移命令看到最新的环境覆盖。
- 配置目标还包括 npm `.npmrc` 的 `prefix`/`cache`、Rust `rustup/settings.toml` 的 `default_toolchain`（`rustup.user`/`rustup.managed`，保留 TOML 注释与 `[overrides]`）、Maven `settings.xml` 的 `localRepository`、pip 配置的 `index-url`（`pip.config`，同步更新已有节并补写 `[global]`，保留注释与行尾）NuGet `NuGet.Config` 的 `nuget.org` 包源（`nuget.config`，保留其他包源、认证与注释），uv `uv.toml` 的默认索引与 Python 安装镜像（`uv.config`，保留注释与其他字段），以及 pub / Flutter 镜像配置（`pub.mirror`：通过用户环境变量 `PUB_HOSTED_URL` / `FLUTTER_STORAGE_BASE_URL` 生效，支持预设、备份与回滚，无需文件快照）。
- 工具链详情页的通用环境变量配置通过 `Engine.PlanSetUserEnv`（操作 `env.set`）完成：只修改当前用户环境变量，拒绝 `PATH`、非法变量名以及由已激活工具链管理的键，设置 `RequiresRestart=true`。
- 全局包：`PlanPackageUninstall` / `PlanPackageUpgrade` 根据包 ID 前缀确定 provider，重新枚举 `GlobalPackages` 找到对应包（防止使用过期信息），调用 provider 的原生包管理器方案（卸载标记为破坏性）。

### Doctor

`Engine.Doctor` 汇总：各 provider 检测错误/panic（`error`）、检测 `Issues`（`warning`）、provider `Diagnoser` 结果、选择状态问题（选中安装缺失 → warning；激活项与选中项不一致 → info；存在托管安装但未激活 → info）、工作区根目录有效性（warning）。输出按严重级别的统计与可读建议。Provider 的 `Diagnose` 结果由引擎补全 `ID`/`Provider` 与默认级别。

### 并发与持久化

- `Store` 使用互斥锁保护状态；`Mutate` 基于深拷贝，失败时内存状态不变；写入通过临时文件 + 重命名原子替换。
- `Engine` 的 `plans` 映射、任务事件监听器、激活操作、隔离区操作均有各自互斥锁。
- `TaskManager` 对内存任务与磁盘文件同步；服务重启后从任务目录懒加载历史任务。
- `fsutil.AtomicWriteFile` 保留已有文件权限；`SnapshotStore` 的索引与内容同样原子写入。

## CLI 结构（`internal/cli`）

- `root.go`：全局参数（`--json`、`--yes/-y`、`--dry-run`、`--no-color`）、`getApp` 装配、任务事件渲染（仅在非 JSON 且正在执行方案时输出到 stderr）、`runPlan`（预览、确认、应用、输出）。
- `printPlan`：中文方案预览，展示标题、摘要、破坏性/提权/重启/手动标记、预计占用、步骤及风险、手动命令、警告。
- `render.go`：各 DTO 的人类可读渲染（含敏感字段遮盖）。
- 子命令文件：`toolchain.go`、`config.go`、`deps.go`、`misc.go`。
- 退出码：0 成功（含手动方案）；1 错误；130 上下文取消。

## 桌面端（`cmd/lambda-gui` + `frontend/`）

- `cmd/lambda-gui/main.go`：解析版本信息、调用 `app.New`、嵌入前端资源、创建 Wails 应用与主窗口，注册 `lambda:task` 事件桥。
- `cmd/lambda-gui/service.go`：`Service` 结构作为唯一绑定服务，暴露引擎能力给前端；方法以 `ctx context.Context` 开头（由 Wails 自动注入），返回 `(T, error)`。通过 `wails3 generate bindings -b -clean -d frontend/dist/bindings ./cmd/lambda-gui` 生成纯 JS 绑定（ES 模块，导入 `/wails/runtime.js`）。原生文件/目录对话框被用户取消时返回空路径而非错误。
- `cmd/lambda-gui/main.go`：启动后台存储统计刷新协程（`StartDepsAutoRefresh`）与自动更新检查协程（启动后延迟约 1.5 秒首次检查，之后每 6 小时一次），随应用退出取消。
- 桌面端自更新：`GetAppUpdate` 返回缓存结果，`CheckAppUpdate` 查询 GitHub Releases 并通过 `lambda:update` 事件广播，`PlanAppUpdate` 生成更新计划（下载更新包 → 校验 SHA-256 → 替换应用文件 → 重启应用）并交给 `Engine.PublishPlan`。任务 `app.update` 成功完成后，服务层启动新版本进程并退出当前进程；旧可执行文件在下一次启动时由 `CleanupOld` 清理。更新包通过 `fetch` 下载，因此与工具链下载一样支持系统代理与 GitHub 镜像降级。
- 前端国际化：`frontend/dist/js/i18n.js` 以中文原文为翻译键，`t()` 插值并回退到中文；语言模式（跟随系统 / 简体中文 / English）保存在 `localStorage`，切换语言时重绘导航与当前页面。
- `cmd/lambda-gui/wails_windows_{amd64,arm64}.syso`：由 `wails3 generate syso` 生成的 Windows 图标、清单（`asInvoker`、DPI 感知）与版本资源，构建 Windows 目标时自动嵌入；其他平台忽略。
- `frontend/embed.go`：`//go:embed all:dist` 将纯静态前端嵌入二进制，由 `application.BundledAssetFileServer` 提供；无需开发服务器或 Node。
- 前端代码位于 `frontend/dist/`：`index.html`、`css/`、`js/`（ES 模块，无框架）、`bindings/`（生成物）。`frontend/tests/` 仅用于 Node 内置测试运行器（`node --test "frontend/tests/*.test.js"`）的可选单元测试。纯函数（格式化、版本过滤、提供者/配置搜索与分组、国际化）拆分为 `format.js`、`versionfilter.js`、`providerfilter.js`、`i18n.js` 以便单测；工具链页与配置页使用可搜索侧边栏，全局 `Ctrl+K` 优先聚焦当前页搜索框。

## 扩展点

1. **新增工具链**：实现 provider 接口并注册到 `internal/providers/all`（详见 `docs/PROVIDERS.md`）。
2. **新增配置目标**：在 provider 的 `ConfigTargets` 中返回新的 `config.Target`；前端表单完全由字段 schema 驱动，无需改 UI。
3. **新增可迁移缓存**：在 `StorageLocation.RelocateKind` 增加标识，并在 `engine/relocate.go` 的规划与应用分支中实现对应配置更新。
4. **新增工作区产物类型**：扩展 `engine/deps.go` 的 `workspaceArtifacts`。
5. **新增 GUI 功能**：在 `cmd/lambda-gui/service.go` 增加方法 → 重新生成绑定 → 在 `frontend/dist/js/` 中调用。
