# 命令行使用手册

`lambda` 与桌面端共享同一核心引擎与状态文件。所有修改操作都遵循「计划 → 预览 → 应用 → 校验」流程。

## 全局参数

| 参数 | 说明 |
| --- | --- |
| `--json` | 机器可读输出。stdout 仅包含 JSON；进度、确认提示与错误信息写入 stderr。 |
| `--yes`, `-y` | 跳过交互确认。stdin 非交互时必须显式提供，否则会报错而不是挂起。破坏性操作在交互模式下需要输入完整的 `yes`。 |
| `--dry-run` | 只生成并输出方案，不执行任何修改。 |
| `--no-color` | 禁用 ANSI 颜色（也可通过 `NO_COLOR` 环境变量控制）。 |

退出码：`0` 成功（包括只输出命令的手动方案）；`1` 一般错误；`130` 上下文被取消（Ctrl+C）。

## 只读/信息命令

```bash
lambda version            # 版本、commit、构建日期、Go 版本/平台、数据目录
lambda providers          # provider ID、名称、描述、能力
lambda scan [--provider go]
lambda list [provider]
lambda versions <provider>
lambda updates
lambda doctor
lambda task list
lambda task show <task-id>
lambda settings show
```

`--json` 示例：

```bash
lambda scan --json | jq '.detections[] | {provider: .provider, found: .found}'
lambda doctor --json
lambda config export --json        # 导出包（敏感字段已遮盖）
```

## 工具链安装与管理

```bash
# 安装（默认生成 plan 并交互确认；-y 跳过确认；--dry-run 只预览）
lambda install go 1.25.0 --activate
lambda install go 1.25.0 --activate --yes --json

# 升级指定安装（plan 中的 Target 为新版本）
lambda upgrade go go:<installation-id>

# 卸载 Lambda 托管的安装（破坏性；当前激活的安装会被拒绝）
lambda uninstall go go:<installation-id>

# 将外部安装转入 Lambda 托管（复制到托管目录并登记为 managed 安装）
lambda adopt go go:<installation-id> --activate
lambda adopt uv uv:<installation-id> --remove-source

# 激活 / 停用（修改用户 PATH 与环境变量，修改前自动备份）
lambda activate go go:<installation-id>
lambda deactivate go
```

- 对于系统级或需要提权的操作，命令会输出「手动方案」（`Manual=true`，`Commands` 列出命令）并以 0 退出，不会自动执行。
- `install` 的 `--activate` 会在安装成功后自动生成并执行激活步骤。
- `adopt` 将外部（非 Lambda 托管）安装复制到 `<DataDir>/toolchains/<provider>/...` 并登记为托管安装。`--remove-source` 会在托管副本校验成功并落盘后永久删除原安装目录（破坏性方案，需要完整确认；删除失败时保留已落盘的托管副本并给出警告），`--activate` 或在原安装已选中时自动激活托管安装。方案阶段严格只读：不复制、不删除，若目标版本目录已存在则直接拒绝。Rust 仅支持由外部 rustup 管理的工具链，uv 共享目录只复制/删除 uv 自身组件。

## 配置与镜像

```bash
lambda config list
lambda config show npm.user
lambda config set npm.user --preset npmmirror
lambda config set npm.user --preset npmmirror --set proxy=http://127.0.0.1:7890
lambda config set cargo.user --set "registry=sparse+https://rsproxy.cn/index/"
lambda config set go.env --preset goproxy.cn
lambda config set maven.settings --preset aliyun
lambda config set pnpm.registry --preset npmmirror
lambda config set gradle.init --preset aliyun
lambda config set pip.config --preset tsinghua
lambda config set uv.config --preset tsinghua
lambda config set nuget.config --preset huawei
lambda config set pub.mirror --preset flutter-io-cn
lambda config test pnpm.registry
lambda config test npm.user
lambda config test npm.user --set registry=https://registry.npmmirror.com/
lambda config test pip.config --set index-url=https://pypi.tuna.tsinghua.edu.cn/simple
lambda config test uv.config --set index-url=https://pypi.tuna.tsinghua.edu.cn/simple
lambda config test pub.mirror --set PUB_HOSTED_URL=https://pub.flutter-io.cn
lambda config snapshots [npm.user]
lambda config restore <snapshot-id>

# 导出 / 导入（迁移）
lambda config export                       # JSON 输出到 stdout，敏感字段为空
lambda config export -o lambda-config.json # 原子写入文件（0600）
lambda config export --include-secrets -o full.json
lambda config import lambda-config.json
lambda config import lambda-config.json --yes --json
```

- `config set` 先生成方案；写入前自动为配置文件创建快照（`Snapshots`），`config restore` 恢复前还会再次快照当前内容。`pub.mirror` 通过用户环境变量 `PUB_HOSTED_URL` 与 `FLUTTER_STORAGE_BASE_URL` 生效，不修改系统级配置，支持官方、Flutter 中国社区、清华 TUNA、上海交大与中科大预设。
- 预设值与自定义 `--set` 可以组合，后者优先。未知字段/预设会报错。
- `config import` 的文件大小上限为 4 MiB，schema 版本高于 1 会被拒绝；本机不存在的目标或字段会被跳过并在警告中列出；敏感字段为空表示保留本机值。
- `config show`、`config export`（默认）和日志不会输出敏感字段的明文。

## 依赖与存储

```bash
lambda deps scan                            # 位置、全局包、工作区产物与分类汇总
lambda deps clean <location-id>              # 默认移入隔离区（可恢复）
lambda deps clean <location-id> --permanent  # 永久删除（破坏性）
lambda deps clean id1 id2 --yes

lambda deps relocate <location-id> /abs/new/cache
lambda deps relocate <location-id> /abs/new/cache --remove-old
lambda deps relocate go:GOPATH /abs/new/gopath
lambda deps relocate go:GOBIN /abs/new/bin --remove-old
lambda deps relocate rust:CARGO_HOME /abs/new/cargo
lambda deps relocate node:NPM_CONFIG_PREFIX /abs/new/npm-global
lambda deps relocate java:MAVEN_REPOSITORY /abs/new/m2
lambda deps relocate python:PIP_CACHE_DIR /abs/new/pip-cache
lambda deps relocate uv:UV_CACHE_DIR /abs/new/uv-cache
lambda deps relocate dotnet:NUGET_PACKAGES /abs/new/nuget
lambda deps relocate flutter:PUB_CACHE /abs/new/pub-cache

lambda deps quarantine list
lambda deps quarantine restore <quarantine-id>
lambda deps quarantine purge <quarantine-id>  # 永久删除（破坏性）

lambda deps package uninstall <package-id>
lambda deps package upgrade <package-id>
```

- `deps scan` 会为存储位置、全局包与工作区产物生成稳定 ID；请使用扫描结果中的 ID 调用后续命令。
- 清理前会重新校验安全规则：拒绝根目录、用户主目录、Lambda 数据/配置/托管目录及其上级目录；项目产物必须位于已添加的工作区目录内。
- `deps relocate` 会复制到新位置并更新对应配置（Go `go env`、npm `.npmrc`、Maven `settings.xml` 或当前用户环境变量）；默认保留旧目录。加 `--remove-old` 时计划会被标记为破坏性，仅当配置校验成功后才删除旧目录。可用 `<provider>:<KEY>` 直接定位，如 `go:GOPATH`、`rust:CARGO_HOME`、`node:NPM_CONFIG_PREFIX`、`java:MAVEN_REPOSITORY`、`python:PIP_CACHE_DIR`、`uv:UV_CACHE_DIR`、`dotnet:NUGET_PACKAGES`、`flutter:PUB_CACHE`；迁移 `GOPATH` 时会同步更新位于旧 `GOPATH` 内的缓存/工具目录配置，迁移 `CARGO_HOME`/`RUSTUP_HOME` 时会同步已激活 Rust 工具链中的路径。若 Go 目录被环境变量覆盖，计划会同步更新当前用户环境变量（不修改系统级配置），失败时连同 `go env` 一起回滚；`npm_config_cache`/`npm_config_prefix`（或大写形式）覆盖 `.npmrc` 时仍会拒绝迁移并提示先移除。

## 设置

```bash
lambda settings show
lambda settings workspace add D:\code\my-project
lambda settings workspace remove D:\code\my-project
lambda settings workspace set D:\code\a D:\code\b

lambda settings data-dir show
lambda settings data-dir set D:\lambda-data              # 迁移现有数据（--migrate 默认 true）
lambda settings data-dir set D:\lambda-data --migrate=false  # 仅切换目录
lambda settings data-dir set D:\lambda-data --remove-old     # 迁移校验后删除旧目录（破坏性）
lambda settings data-dir default                        # 恢复默认数据目录

lambda settings scan-dir list [provider]
lambda settings scan-dir add <provider> <directory> [directory...]
lambda settings scan-dir remove <provider> <directory> [directory...]
lambda settings scan-dir set <provider> [directory...]
lambda settings scan-dir clear <provider> [provider...]

lambda settings clear-data tasks snapshots   # 清空指定类别（先预览后执行，破坏性）
lambda settings clear-data --all             # 选择全部类别：tasks/snapshots/quarantine/downloads/settings
```

工作区目录与手动检测目录必须存在且为目录，每个列表最多 50 个，会自动去重（大小写/符号链接规范化）。`remove` 与 `set` 支持路径规范化匹配。数据目录修改在便携模式（`LAMBDA_HOME`）下不可用；迁移方案会更新状态、托管安装 ID 与已激活环境变量，默认保留旧目录，失败时回滚。

`clear-data` 支持以下类别：`tasks`（已完成任务记录、日志与方案快照；存在进行中任务时会拒绝）、`snapshots`（配置快照）、`quarantine`（隔离区文件与索引）、`downloads`（安装包下载缓存）、`settings`（工作区根目录与手动检测目录设置）。清空计划标记为破坏性操作且不可恢复，不影响受管工具链、激活环境与配置文件。

## 任务

所有通过 CLI 应用的操作都会创建后台任务并持久化：

```bash
lambda task list
lambda task show <task-id>
lambda task cancel <task-id>
```

`task cancel` 只能取消当前进程中仍在运行的任务；历史任务记录在 `<DataDir>/tasks/` 下。

## 环境变量

| 变量 | 作用 |
| --- | --- |
| `LAMBDA_HOME` | 便携/隔离模式根目录（`config/`、`data/`、`cache/`）；该模式下数据目录固定，不能修改 |
| `LAMBDA_USER_HOME` | 覆盖用户主目录（测试/沙箱用） |
| `NO_COLOR` | 禁用彩色输出 |
| `GOPROXY` 等 | 某些工具链配置与迁移会读取宿主环境变量，进程环境变量优先于工具配置文件 |
