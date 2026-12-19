# 参与贡献

感谢你愿意改进 Lambda！本文说明开发流程、代码约定以及如何新增工具链适配器。

## 开始之前

- 请先搜索是否已有相关 Issue / PR，避免重复工作。
- 对于较大的功能（尤其是会修改用户环境的操作），建议先开 Issue 讨论方案。
- 提交 PR 即表示你同意以 Apache License 2.0 授权你的贡献。

## 开发环境

项目结构、常用命令、构建参数与前端开发约定见 [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md)；架构与核心流程见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。

- Go 1.27+（版本以 `go.mod` 为准）。中国大陆网络环境推荐设置：
  ```bash
  export GOPROXY=https://goproxy.cn,direct
  ```
- 前端不需要 Node.js、npm 或打包器：界面是纯 HTML/CSS/ES 模块，由 Go `embed` 打包。只有运行可选的 JS 单元测试时才需要 Node 22+（`node --test "frontend/tests/*.test.js"`）。
- 重新生成 Wails JS 绑定需要 Wails v3 CLI（`wails3`），只有修改桌面端绑定服务的方法签名时才需要执行；替换 `icon/lambda-256.png` 后运行 `make icons`（需要 Python + Pillow 与 `wails3`）即可同步桌面端/前端图标并重新生成 `cmd/lambda-gui/wails_windows_*.syso`；仅修改 Windows 清单或版本信息时可单独运行 `make syso`。

常用命令：

```bash
make fmt          # gofmt -w
make vet          # go vet ./...
make test         # go test ./...
make test-js      # node --test "frontend/tests/*.test.js"（可选）
make verify       # 检查格式 + vet + 测试
make build        # 构建 CLI 与 GUI 到 build/bin
make icons        # 从 icon/lambda-256.png 同步全部图标并重新生成 syso（需要 Pillow + wails3）
make syso         # 重新生成 Windows 图标/清单/版本资源（需要 wails3）
```

Windows 下 `make` 可通过 Git Bash / MSYS2 或 `go run` 等价命令执行。

## 代码约定

- 遵循 Go 官方风格，提交前运行 `gofmt`；不要手工调整 import 分组以外的格式。
- 面向用户的文本（界面、CLI、方案、错误信息、日志）使用中文优先、清晰一致的表述。
- 所有写操作必须遵循 **Plan → Preview → Apply → Verify**：
  - 检测（`Detect`/`Scan`/`DepsScan`/`Doctor`）与规划（`Plan*`）方法严格只读；
  - 写入前创建快照或备份，写入后回读校验；
  - 可能失败的多步操作要提供回滚路径；
  - 破坏性操作必须在 `domain.Plan.Destructive` 中标记。
- 用户可见的修改只能作用于用户级目录与用户明确指定的路径；不要自动提权，不要修改系统级配置。
- 不在日志、计划、错误信息中泄露密钥、令牌等敏感值。
- 不引入不必要的大型依赖；新增依赖请在 PR 中说明理由并更新 `NOTICE`。
- 前端不引入框架、打包器或 npm 运行时依赖；所有动态内容需正确转义，避免 `innerHTML` 注入。新增界面文案使用 `i18n.js` 的 `t()` 包裹，并在英文词典中补充对应翻译。

## 新增工具链 Provider

1. 阅读 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) 与 [docs/PROVIDERS.md](docs/PROVIDERS.md)。
2. 在 `internal/providers/<id>/` 新建包，实现 `core.Provider`（`Info`、`Detect`），并按需实现 `VersionLister`、`Installer`、`ConfigSource`、`StorageSource`、`PackageManager`、`Diagnoser`。
3. 在 `internal/providers/all/all.go` 中注册新的 provider。
4. 为检测、版本列表、安装/计划、配置与存储逻辑编写使用伪造执行器与 `httptest` 的单元测试；**测试不得依赖本机真实工具链或修改真实用户环境**。
5. 在 `README.md` 的支持矩阵与 `CHANGELOG.md` 的 `[Unreleased]` 部分补充说明。

## 测试要求

- 新功能需要包含单元测试；修复缺陷时尽量添加能复现问题的回归测试。
- 测试使用临时目录（`t.TempDir()`）、注入的 `core.Executor` / `platform.EnvApplier` 与 `httptest.Server`，不得访问外网或修改真实注册表 / `~/.npmrc` / 用户 PATH。
- 改动引擎或核心流程时请覆盖失败路径（冲突检测、回滚、受保护路径拒绝等）。
- 提交前确保 `make verify` 通过。

## 提交与 Pull Request

- 提交信息建议使用简洁的祈使句或 Conventional Commits 风格（如 `feat(node): ...`、`fix(engine): ...`）。
- 一个 PR 尽量聚焦一个主题，说明变更内容、动机与验证方式（附上执行过的命令或截图）。
- 涉及界面改动的 PR 请附上深色/浅色主题截图或说明。
- 不要提交构建产物、本地状态文件、密钥或 `.env`。
- 维护者会在合并前运行 CI（格式检查、`go vet`、Go 测试、前端可选测试、CLI/GUI 构建）。

## 行为准则

请保持尊重、友善与建设性的沟通。骚扰、歧视或人身攻击不会被容忍。
