# Provider 开发指南

Lambda 的所有工具链支持都以 Provider 的形式接入。引擎只依赖 `internal/core` 的接口，不包含任何针对具体工具链的分支（个别通用特性如 `RelocateKind` 是数据驱动的）。新增一个工具链通常只需要：

1. 新建 `internal/providers/<id>/` 包；
2. 实现 `core.Provider` 及需要的可选接口；
3. 在 `internal/providers/all/all.go` 注册；
4. 编写单元测试（不得修改真实用户环境或访问外网）。

## 接口一览（`internal/core/provider.go`）

```go
type Provider interface {
    Info() domain.ProviderInfo
    Detect(ctx context.Context, rt *Runtime) (domain.Detection, error)
}

type VersionLister interface {
    ListVersions(ctx context.Context, rt *Runtime) ([]domain.VersionOption, error)
}

type Installer interface {
    PlanInstall(ctx context.Context, rt *Runtime, req domain.InstallRequest) (*planner.Plan, error)
    PlanUpgrade(ctx context.Context, rt *Runtime, inst domain.Installation) (*planner.Plan, error)
    PlanUninstall(ctx context.Context, rt *Runtime, inst domain.Installation) (*planner.Plan, error)
}

type Adopter interface {
    PlanAdopt(ctx context.Context, rt *Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error)
}

type ConfigSource interface {
    ConfigTargets(ctx context.Context, rt *Runtime) ([]*config.Target, error)
}

type StorageSource interface {
    StorageLocations(ctx context.Context, rt *Runtime) ([]domain.StorageLocation, error)
}

type PackageManager interface {
    GlobalPackages(ctx context.Context, rt *Runtime) ([]domain.GlobalPackage, error)
    PlanUninstallPackage(ctx context.Context, rt *Runtime, pkg domain.GlobalPackage) (*planner.Plan, error)
    PlanUpgradePackage(ctx context.Context, rt *Runtime, pkg domain.GlobalPackage) (*planner.Plan, error)
}

type Diagnoser interface {
    Diagnose(ctx context.Context, rt *Runtime, detection domain.Detection) ([]domain.Finding, error)
}
```

注册表根据已实现的接口自动生成 `ProviderInfo.Capabilities`（`detect`、`activate` 始终存在）。因此不要仅仅为了「可选」而实现空方法——没有的能力不要实现对应接口。

## 约定与最佳实践

### 通用

- `Info()` 返回稳定的 `ID`（小写、简短，如 `go`、`rust`、`node`、`java`、`python`、`uv`、`flutter`、`dotnet`、`cpp`、`maven`、`gradle`、`cmake`、`vcpkg`、`git`、`gh`、`git-lfs`）、显示名、描述。`ID` 也是状态键、路径组成部分与 ID 前缀。
- `Info()` 可声明 `Category`（`toolchain` 语言工具链 / `tool` 构建与包管理工具 / `vcs` 版本控制与 Git 工具）与 `Ecosystem`（如 `java`、`cpp`、`git`）：前端侧边栏与概览页据此分组，并据此展示「同生态相关工具」。内置分组（`toolchain`、`tool`、`vcs`）在 `frontend/dist/js/providerfilter.js` 中声明固定顺序与中文标签；未声明的旧 provider 默认归入 `toolchain`，其他未知类别会保留原始名称显示。
- 所有方法都必须尊重 `ctx`（取消/超时）；不要在没有超时的情况下运行外部命令或发起 HTTP 请求。
- 通过 `rt.Exec` 执行外部命令、`rt.HTTP` 发起网络请求、`rt.Getenv` 读取环境变量（它会把选中安装的激活环境与覆盖值考虑在内）、`rt.Paths` 获取目录、`rt.DownloadLock(path)` 串行化同一路径的下载、`rt.NowTime()` 读取时钟。
- 中文优先：方案标题、步骤说明、警告、错误信息尽量使用清晰的中文。
- 不在任何返回值中放入凭据（令牌、密码、完整认证配置）。

### 检测（Detect）

- **严格只读**：只能读取文件/目录、注册表/环境信息、执行版本查询命令（如 `go version`、`node --version`），不得创建、修改、删除任何文件或环境变量。
- 从多个来源发现安装：
  - PATH（通过 `rt.Exec.LookPath` 及版本查询）；
  - 常见环境变量（`GOROOT`、`JAVA_HOME`、`RUSTUP_HOME`、`CARGO_HOME` 等）；
  - 常见用户级安装位置与版本管理器目录（如 `~/.sdkman`、`~/.nvm`、`~/.cargo`）；
  - Lambda 托管目录（`rt.Paths.ManagedDir/<id>`）：通过 `core.IsWithin(rt.Paths.ManagedDir, path)` 判断 `Managed=true`，`Source="managed"`；
  - 用户手动指定的检测目录：通过 `rt.ScanDirs(info.ID)` 读取（已校验、去重，由设置页 / `lambda settings scan-dir` 配置），并像其他来源一样只读探测、去重。
- 为每个安装生成稳定 ID：`core.InstallationID(providerID, core.CanonicalPath(path))`（Windows 上路径小写规范化）；同时填好 `Provider`、`Name`、`Version`、`RawVersion`、`Path`、`Executable`、`Source`、`Managed`，以及用于激活的 `Activation{PathDirs, Env}`。
- 同一个物理安装只报告一次（按规范路径去重）；可以设置 `ActiveID` 指向 PATH 上实际生效的安装。
- 不要因为单个工具缺失而返回错误；把问题放进 `Detection.Issues`（`[]string`，用户可见的中文提示）。只有整体检测无法进行时才返回 `error`。
- 声明为「相关工具」的二进制（npm、cargo、mvn、gradle、cmake、vcpkg 等）可以放入 `Detection.Tools`（`[]domain.Tool`：`ID`/`Name`/`Kind`/`Version`/`Path`/`Provider`），不要求都是完整工具链安装。若该工具本身也由 Lambda 的某个 provider 管理，可设置 `Tool.InstallProvider`（目标 provider ID）与 `Tool.Managed`（是否位于托管目录）；前端会展示受管标记并在「相关工具」表格中提供跳转到对应 provider 的操作。

### 版本列表与安装（Installer）

- `ListVersions` 从官方源获取版本列表并映射为 `domain.VersionOption{Version, Label, Latest, LTS, Prerelease, ...}`；遵守 `rt.HTTP` 客户端（使用 `fetch.GetJSON`/`fetch.GetBytes` 带大小限制与超时）。
- `PlanInstall` 只做校验、计算目标路径与命令，返回 `*planner.Plan`，不得在规划阶段下载或写入。`Apply` 闭包内完成：
  1. 下载到临时/缓存路径（`fetch.DownloadFile`，提供期望 SHA-256 或 SHA-512）；
  2. 解压到暂存目录（`fetch.ExtractArchive`，`strip` 去掉归档顶层目录）；
  3. 校验可执行文件存在，原子重命名到 `<ManagedDir>/<id>/<version>`；
  4. 失败时清理暂存目录，不破坏已有安装；
  5. 返回 `domain.PlanResult{Message, ChangedPaths}`，并通过 `planner.Reporter` 汇报进度/日志。
- 进度百分比使用 `rep.Progress(percent, message)`（0–100），日志使用 `rep.Log(level, message)`。
- `Plan.Target` 指向新安装（`Activation` 等填充完整）；若请求激活，引擎负责在成功后设置激活（provider 不需要自己改 PATH）。
- `PlanUpgrade`：仅针对 Lambda 托管安装生成升级方案（通常等价于安装新版本 + 返回新 `Target`，然后由引擎/用户激活并移除旧版本）；不要对非托管安装返回自动方案，可返回 `planner.ManualPlan` 或明确错误。
- `PlanUninstall`：只能自动卸载 `inst.Managed == true` 且位于 `rt.Paths.ManagedDir` 内的安装；其他情况返回 `planner.ManualPlan` 或错误。校验路径在托管目录内，使用 `fsutil.SafeRemoveAll`，不要删除 Lambda 目录之外的路径。卸载当前激活安装在引擎层会被拒绝。
- 无法自动安装的工具链（例如需要系统包管理器、提权或安装器的场景）应返回 `planner.ManualPlan(domain.Plan{...}, commands, summary)`：仅列出用户可执行的命令与说明，绝不自动提权。

### 转入托管（Adopter）

- 实现 `core.Adopter` 会由注册表自动声明 `adopt` 能力。`Engine.PlanAdopt` 只接受非托管且不在 `rt.Paths.ManagedDir` 内的安装；引擎会校验方案目标位于托管目录内，并规范化 `Target`（`Provider`、`Source="managed"`、`Managed=true`）。
- `PlanAdopt` **严格只读**：校验 `inst` 非托管、版本有效、源路径可安全转入（`core.ValidateAdoptSourcePath`，拒绝空/相对路径、受保护目录、WindowsApps、系统共享目录、托管目录内路径、符号链接根目录等）、目标版本目录尚不存在、托管根目录有效、源可执行文件存在。规划阶段不得创建目录或复制文件。
- 推荐使用 `internal/adopt.Build`，传入 `adopt.Options`：`Provider`、`Name`、`Label`、`Version`、`SourcePath`、`ManagedRoot`、`TargetPath`、`ExecutableRel`、`Activation`、`Details`、`Warnings`、`RemoveSource` 等。特殊布局（如 uv 仅复制组件文件、Rust 需要准备 rustup 代理入口）可通过 `CopyFn`、`VerifyFn`、`AfterCommit`、`RemoveSourceFn`、`MeasureSize` 定制。
- `Apply` 将源复制到托管根目录下的随机暂存目录，校验可执行文件/目录结构后原子重命名为 `TargetPath`；任何步骤失败都会回滚暂存目录或已落盘目标。`AfterCommit` 失败时删除已落盘目标，适合初始化配套目录（如 Rust 的托管 `RUSTUP_HOME`/`CARGO_HOME` 代理入口）。
- 设置 `RemoveSource` 时方案为破坏性操作；仅在托管副本校验成功并落盘后删除原目录。原目录删除失败时保留托管副本并以警告结束，不做静默回滚。删除源前不要修改源目录内容。
- 返回的 `Plan.Target` 应指向托管安装（`Managed=true`、`Source="managed"`），并填写托管目录下推导的 `Activation` 与必要 `Details`；引擎在请求 `Activate` 或原安装已选中时自动激活。
- 常见布局：`<ManagedDir>/<provider>/<version>`；Rust 使用独立的托管 `rustup`/`cargo` 目录，仅支持转入外部 rustup 工具链；uv 若源目录包含其他工具则只复制/删除 `uv`、`uvx`、`uvw` 组件。

### 激活信息（Activation）

`domain.Activation`：

- `PathDirs`：需要加入 PATH 的 bin 目录（通常为安装根目录下的 `bin`）；
- `Env`：需要设置的的环境变量（如 `GOROOT`、`JAVA_HOME`、`RUSTUP_HOME`、`CARGO_HOME`）。
- 如果无法可靠推导（非标准安装、路径缺失），返回 `nil`，引擎会在方案中说明并禁用激活。

### 配置（ConfigSource）

- 使用 `internal/config` 提供的构造器/编辑器，或自行实现 `config.Target`：
  - `Info`：`ID`（全局唯一，约定 `<tool>.<scope>`，如 `npm.user`、`pnpm.registry`、`pip.config`、`uv.config`、`pub.mirror`、`cargo.user`、`go.env`、`maven.settings`、`gradle.init`、`nuget.config`）、`Name`、`Description`、`Path`、`Fields`（`Key`/`Label`/`Description`/`Type`/`Placeholder`/`Sensitive`/`Required`）、`Presets`、`Notes`。
  - 一个 provider 可以返回多个目标（如 Node 同时返回 npm 与 pnpm 配置），前端会按 provider 自动分组并支持搜索。若某个 provider 只有部分变体需要配置能力，可用包装类型仅在该变体上实现 `ConfigSource`（参考 `buildtools.GradleProvider`）。
  - `Read`：返回当前有效值、来源、是否存在、警告（默认值也要返回，便于 UI 展示）。
  - `PlanWrite(desired)`：合并后的完整期望值 → 只读校验，无变化返回 `fmt.Errorf("配置没有变化")`（导入逻辑依赖此判断），否则返回 `*planner.Plan`。方案应设置 `SnapshotPaths`（要备份的配置文件）；`TargetDescription` 为文件路径。写入时保留注释/未知字段，原子写入并回读校验。
  - `Test`：连通性测试（可用 `config.TestHTTP`）；无测试目标时给出说明并返回 `Reachable=false` 或合理结果。
- 只有相关工具存在时才返回目标（或始终返回并给出默认值，视需求而定）。确保重复调用 `ConfigTargets` 不产生副作用，`ID` 稳定。

### 存储（StorageSource）

- 返回用户级缓存/工具目录：`ID`（留空时引擎用 `core.LocationID(provider, kind, canonicalPath)` 生成）、`Kind`（`cache`/`tools`/`artifact`）、`Name`、`Path`、`Cleanable`、`Risk`、`Description`。
- 只有确认可安全清理的目录才设 `Cleanable=true`；不要把工具链安装目录、项目源码或 Lambda 自身目录列为可清理。不要返回用户主目录本身。
- 可迁移缓存设置 `Relocatable=true` 与 `RelocateKind`（`go.modcache`、`go.cache`、`go.gobin`、`go.gopath`、`npm.cache`、`npm.prefix`、`maven.repository`、`env:<ENV_KEY>`）。不在 `StorageLocations` 中展示但需要按详情卡片或环境变量迁移的目录可由 provider 实现可选的 `core.RelocationResolver` 接口，由引擎通过 `Provider` + `EnvKey` 解析（Go 支持 `GOMODCACHE`、`GOCACHE`、`GOBIN`、`GOPATH`；Rust 支持 `CARGO_HOME`/`RUSTUP_HOME`，Node 支持 `npmPrefix`/`npmCache`，Java 支持 `mavenRepository`，Python 支持 `pipCache`，uv 支持 `uvCache`（`UV_CACHE_DIR`），Flutter 支持 `pubCache`，.NET 支持 `nugetPackages`/`nugetHTTPCache`）。使用 `env:<ENV_KEY>` 的迁移会写入当前用户环境变量并重映射已激活工具链中的旧路径，`PATH` 与 Lambda 托管目录会被拒绝。
- 目录不存在时仍可返回（`Exists` 由引擎重新计算），但 `Cleanable` 与提示应合理。

### 全局包（PackageManager）

- `GlobalPackages` 通过原生工具查询全局安装的包（如 `npm ls -g --json`、`cargo install --list`），为每个包计算稳定 `ID`（`core.PackageID(provider, manager, name, version, path)`）并尽量填充 `Path`、`Runtime`、`InstallationID`。
- `PlanUninstallPackage` / `PlanUpgradePackage` 返回通过原生包管理器执行的方案（如 `npm uninstall -g <name>`、`cargo install --force <name>`），不要直接删除包目录；卸载标记 `Destructive`。如果对应运行时/安装不可用，返回清晰的错误或手动方案。

### 诊断（Diagnoser）

- 返回 `[]domain.Finding`：`ID`、`Severity`（`info`/`warning`/`error`）、`Provider`、`Title`、`Detail`、`Suggestion`、`Commands` 等。引擎会补全 provider 与默认级别（以及缺失的 ID）。
- 关注环境不一致（如 `GOROOT` 与实际二进制不匹配、镜像配置异常、缓存权限问题、缺少推荐配套工具等）。

## 最小示例

```go
package mytool

import (
    "context"
    "time"

    "github.com/jeanhua/lambda/internal/core"
    "github.com/jeanhua/lambda/internal/domain"
)

type Provider struct{}

func New() core.Provider { return &Provider{} }

func (p *Provider) Info() domain.ProviderInfo {
    return domain.ProviderInfo{
        ID:          "mytool",
        Name:        "MyTool",
        Description: "MyTool 工具链适配器",
    }
}

func (p *Provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
    det := domain.Detection{Provider: "mytool", Installations: []domain.Installation{}}
    bin, err := rt.Exec.LookPath("mytool")
    if err != nil {
        det.Issues = append(det.Issues, "未在 PATH 中找到 mytool")
        return det, nil
    }
    res, err := rt.Exec.Run(ctx, core.ExecRequest{Command: bin, Args: []string{"version"}, Timeout: 5 * time.Second})
    // ... 解析版本，构造 Installation（含 ID、Activation），det.Found = true
    _ = res
    return det, nil
}
```

注册到 `internal/providers/all/all.go`：

```go
func Register(reg *core.Registry) error {
    if err := reg.Register(mytool.New()); err != nil {
        return err
    }
    // ...其他内置 provider
    return nil
}
```

> 具体字段名请以 `internal/domain/models.go` 与现有 provider（`golang`、`node`、`rust`、`java`、`python`、`uv`、`flutter`、`dotnet`、`cpp`、`buildtools`、`gittools`）为准。

## 测试

- 使用注入的 `core.Executor` 假实现来模拟版本输出与包管理器命令；使用 `httptest` 模拟版本 API 与下载。
- 使用临时目录构造 `core.Paths`（`Home`、`ManagedDir` 等均指向 `t.TempDir()`），不要读写真实用户目录。
- 覆盖：未安装时的检测、多来源检测与去重、托管安装标记、版本解析、安装失败/校验失败、解压安全（含 `.tar.xz`）、配置读写保留未知字段、存储枚举、包管理方案与诊断。
- 运行 `GOPROXY=https://goproxy.cn,direct go test ./...` 与 `go vet ./...`。

## 新 Provider 检查清单

- [ ] `Info().ID` 唯一且稳定。
- [ ] `Detect` 严格只读、尊重 `ctx`、去重、填充 `Activation`、不因工具缺失返回错误。
- [ ] 安装方案：官方源 + SHA-256 + 暂存/原子落盘 + 失败清理；进度与日志完整；`Target` 正确。
- [ ] 卸载/升级仅限托管安装；不安全场景返回手动方案或错误。
- [ ] 若实现 `Adopter`：`PlanAdopt` 严格只读，经 `internal/adopt.Build` 完成暂存复制、校验、原子落盘与失败回滚；`RemoveSource` 为破坏性且仅在成功后删除源；`Target` 指向托管安装。
- [ ] 配置方案：保留未知内容、原子写入并回读、`SnapshotPaths` 正确、无变化时返回包含「没有变化」的错误。
- [ ] 存储位置不包含受保护目录；仅安全的缓存/工具目录标记 `Cleanable`。
- [ ] 全局包通过原生包管理器操作。
- [ ] 测试只使用临时目录、假执行器与 `httptest`。
- [ ] 已更新 `README.md` 支持矩阵与 `CHANGELOG.md`。
