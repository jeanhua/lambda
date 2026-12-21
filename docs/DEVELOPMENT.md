# 开发指南

本文面向参与 Lambda 开发的贡献者，说明开发环境、常用命令、项目结构与构建方式。功能与使用说明见 [README](../README.md)，贡献流程与代码约定见 [CONTRIBUTING](../CONTRIBUTING.md)。

## 开发环境

- Go 1.27+（版本以 `go.mod` 为准）。中国大陆网络环境建议设置 `GOPROXY=https://goproxy.cn,direct`。
- 桌面端使用 Wails v3。Windows 需要 WebView2 Runtime（Windows 11 通常已预装）与嵌入式 `.syso` 资源；Linux 默认以 `production,purego,gtk3`、`CGO_ENABLED=0` 构建，运行时需要 GTK3 与 WebKit2GTK 4.1；macOS 使用系统 WebKit。
- 前端不需要 Node.js、npm 或任何打包器：界面是纯 HTML/CSS/ES 模块，由 Go `embed` 内嵌。仅运行可选的 JS 单元测试需要 Node 22+。
- 可选工具：`wails3` CLI（重新生成 Wails JS 绑定与 Windows syso 资源）、Python + Pillow（同步图标）。

Windows 上请从 Git Bash / MSYS2 运行 `make`，或直接执行等价的 `go` 命令。

## 常用命令

```bash
make fmt          # gofmt -w cmd internal frontend
make fmt-check    # 检查格式（CI）
make vet          # go vet ./...
make test         # go test ./...
make test-js      # node --test "frontend/tests/*.test.js"（Node 22+，可选）
make verify       # fmt-check + vet + test
make build        # 构建 CLI 与 GUI 到 build/bin
make build-cli VERSION=0.1.0
make build-gui VERSION=0.1.0
make run-cli ARGS='scan'
make run-gui
make bindings     # 重新生成 Wails JS 绑定（需要 wails3）
make icons        # 根据 icon/lambda-256.png 同步图标并重新生成 syso（需要 Pillow + wails3）
make syso         # 重新生成 cmd/lambda-gui/wails_windows_*.syso（需要 wails3）
make release-notes VERSION=v0.1.0   # 预览 GitHub Release 说明
make release-check VERSION=v0.1.0   # 检查发布元数据遗漏（CHANGELOG、wails.yaml、info.json、syso）
```

单个测试：

```bash
go test ./internal/engine -run TestName
go test ./internal/providers/golang -run TestName -v
node --test frontend/tests/format.test.js
```

在 Linux 上，`make vet` / `make test` 会自动附带 `CGO_ENABLED=0` 与 `-tags "production,purego,gtk3"`；直接运行 `go vet ./...` 或 `go test ./...` 时也请带上这些参数，否则 Wails 的默认 cgo 后端会尝试通过 pkg-config 查找 GTK 开发库。

## 项目结构

```text
cmd/
  lambda/             CLI 入口（Cobra）
  lambda-gui/         Wails v3 桌面端入口与绑定服务
internal/
  app/                应用装配（CLI 与 GUI 共用）
  cli/                命令行实现
  core/               Provider SPI、注册表、运行时与路径
  domain/             共享数据模型（Plan、Task、Config、Storage、AppUpdateInfo 等）
  planner/            Plan/Apply 执行模型与手动方案
  config/             配置目标读写、预设、TOML/XML/INI/go env 编辑器、HTTP 测试
  engine/             编排核心：检测、安装、激活、配置、依赖、隔离、迁移、诊断、任务
  providers/
    all/              内置 provider 聚合注册
    golang/ rust/ node/ java/ python/ uv/ flutter/ dotnet/ cpp/ buildtools/ gittools/
  fetch/              经校验的 HTTP 下载、GitHub 镜像降级与安全归档解压
  fsutil/             原子写入、复制、测量、只读安全删除
  platform/           OS 路径、进程执行、系统/环境代理发现、用户环境修改（注册表 / shell 配置块）
  store/              状态与配置快照持久化
  update/             桌面端自更新：版本比较、检查 Release、校验下载、替换与重启
frontend/
  embed.go            嵌入静态前端资源
  dist/               纯 HTML/CSS/ES 模块前端 + 生成的 Wails JS 绑定
  tests/              Node 内置测试运行器的前端单元测试（不参与构建）
build/                应用图标与平台构建资源
docs/                 架构、Provider 开发、CLI、发布与开发说明
scripts/              发布说明提取等辅助脚本
.github/workflows/    CI 与 Release 流水线
```

各包的职责、Provider SPI 与核心流程详见 [ARCHITECTURE](ARCHITECTURE.md)；新增工具链见 [PROVIDERS](PROVIDERS.md)；命令行命令见 [CLI](CLI.md)。

## 桌面端与前端开发

- `cmd/lambda-gui/service.go` 是唯一暴露给前端的 Wails 绑定服务，方法以 `ctx context.Context` 开头并返回 `(T, error)`，内部只调用共享核心。修改导出方法签名后需要重新生成绑定（`make bindings`），并同步更新 `frontend/dist/js/api.js` 与 `frontend/dist/bindings/`。
- 前端代码位于 `frontend/dist/`：`index.html`、`css/app.css`、`js/`（ES 模块，无框架）。纯函数（格式化、版本过滤、提供者/配置搜索与分组、国际化）拆分为独立模块，便于在 `frontend/tests/` 中单测。
- 国际化位于 `frontend/dist/js/i18n.js`：中文原文即翻译键，`t('中文原文', { name })` 返回当前语言文本；英文词典以中文原文为键，缺失条目回退到中文。新增界面文案时直接用 `t()` 包裹，并在 `EN` 中补充英文翻译；静态 HTML 元素可用 `data-i18n` 标记。语言偏好保存在 `localStorage` 的 `lambda.localeMode`（`system` / `zh-CN` / `en`）。
- 更新提示由 Wails 事件 `lambda:update` 推送，任务事件为 `lambda:task`，依赖统计刷新事件为 `lambda:deps`。
- 桌面端自更新位于 `internal/update`：启动后延迟检查并每 6 小时轮询 GitHub Releases，结果通过 `lambda:update` 通知界面；应用更新计划经 `Engine.PublishPlan` 走标准任务生命周期，成功完成任务 `app.update` 后由服务层重启进程。发布产物命名、`SHA256SUMS` 与 Release 非草稿/非预发布约束见 [RELEASING](RELEASING.md)。

## 构建参数

发布构建使用最小化参数：

```bash
# CLI
go build -trimpath \
  -ldflags="-s -w -X main.version=0.1.0 -X main.commit=<sha> -X main.buildDate=<iso8601>" \
  -o lambda ./cmd/lambda

# GUI（生产标签禁用调试工具；Windows 使用 GUI 子系统并内嵌 wails_windows_*.syso）
go build -tags production -trimpath \
  -ldflags="-s -w -H windowsgui -X main.version=0.1.0 -X main.commit=<sha> -X main.buildDate=<iso8601>" \
  -o lambda-gui.exe ./cmd/lambda-gui
```

- 版本号通过 `main` 包的 `version`、`commit`、`buildDate` 注入，同时出现在 `lambda version`、桌面端「关于」与自更新比较中；带不带 `v` 前缀均可。
- Linux GUI 使用 `-tags "production,purego,gtk3"` 与 `CGO_ENABLED=0`；macOS 发布流水线使用 `-tags "production,purego"`。不使用 UPX 压缩。
- Windows 资源：`cmd/lambda-gui/wails_windows_{amd64,arm64}.syso` 由 `wails3 generate syso` 生成，包含图标、`asInvoker` 清单、DPI 感知与版本信息，仅 Windows 目标构建时嵌入。

## 测试约定

- 测试必须隔离：使用 `t.TempDir()`、注入的 `core.Executor` / `platform.EnvApplier` 与 `httptest.Server`，不得访问真实网络、真实用户目录、注册表、`~/.npmrc` 或 PATH。
- 覆盖失败路径（冲突检测、回滚、受保护路径拒绝、校验失败等）；新增功能需附带单元测试。
- 提交前运行 `make verify` 与 `make test-js`（如有 Node）。
