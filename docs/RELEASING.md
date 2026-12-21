# 发布流程

Lambda 使用 GitHub Actions 自动化测试、构建与发布。发布以 **标签（tag）** 为唯一触发源，Release 说明来自 `CHANGELOG.md`。

## 版本约定

- 版本号遵循语义化版本：`vMAJOR.MINOR.PATCH`（如 `v0.1.0`）。
- 预发布版本在版本号后加连字符，如 `v0.2.0-beta.1`、`v1.0.0-rc.2`；流水线会自动标记为 prerelease。
- 标签必须与 `CHANGELOG.md` 中对应的 `## [x.y.z]` 标题一致（标签去掉前缀 `v`）。

## 发布前检查清单

1. 更新 `CHANGELOG.md`：
   - 将 `[Unreleased]` 下的改动整理到新的 `## [x.y.z] - YYYY-MM-DD` 小节；
   - 保留 `[Unreleased]` 用于下一次开发；
   - 更新底部的版本对比链接。
2. 更新 `wails.yaml` 与 `build/windows/info.json` 中的版本号（用于桌面端构建元数据与 Windows 资源）；如图标有变更，先将新图替换到 `icon/lambda-256.png` 并运行 `make icons`（需要 Python + Pillow 与 `wails3`）同步 `build/appicon.png`、`build/icon.ico`、`build/windows/icon.ico`、`frontend/dist/{logo,favicon}.png` 及 `cmd/lambda-gui/wails_windows_{amd64,arm64}.syso`；如仅版本号或清单有变更，运行 `make syso` 重新生成 `.syso` 并提交。
3. 本地验证：
   ```bash
   make release-check VERSION=v0.1.0   # 检查 CHANGELOG、wails.yaml、info.json 与 syso 版本是否遗漏；省略 VERSION 时自动取 CHANGELOG 最新版本
   make verify          # 格式检查 + go vet + go test ./...
   make test-js         # 可选：前端单元测试（需要 Node）
   make build           # 构建 CLI 与 GUI 到 build/bin
   scripts/release-notes.sh v0.1.0   # 预览 Release 说明
   ```
4. 通过 PR 合并到主分支，确保 CI 通过。

## 触发发布

```bash
git tag -a v0.1.0 -m "Lambda v0.1.0"
git push origin v0.1.0
```

推送后 `.github/workflows/release.yml` 会依次执行：

1. **validate**
   - 校验标签格式（`v1.2.3` 或 `v1.2.3-beta.1`）；
   - 用 `scripts/release-notes.sh` 确认 `CHANGELOG.md` 存在对应版本条目且内容非空，并生成 `release-notes.md`；
   - 检查该标签的 GitHub Release 是否已存在，存在则直接失败（不会覆盖已有发布）。
2. **test**：在 Ubuntu 上运行 `go vet`、`go test ./...`（以及可选的前端 JS 测试）。
3. **build-cli**：矩阵构建 CLI 产物：
   - `linux/amd64`、`linux/arm64`、`windows/amd64`、`darwin/amd64`、`darwin/arm64`；
   - 编译参数：`CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=<tag> -X main.commit=<sha> -X main.buildDate=<iso8601>"`；
   - 每个平台打包为 `.tar.gz`（Windows 为 `.zip`）。
4. **build-gui**：在 Ubuntu runner 上使用 `CGO_ENABLED=0` 与 purego 纯 Go 后端交叉编译各平台 Wails 桌面端生产产物（`-tags production -trimpath -ldflags="-s -w ..."`；Linux 追加 `purego,gtk3`，macOS 追加 `purego`；Windows 追加 `-H windowsgui` 并自动内嵌仓库中的 `wails_windows_amd64.syso` 图标/清单/版本资源）：
   - Windows：`lambda-gui-<version>-windows-amd64.zip`（内含 `lambda-gui.exe`）
   - Linux：`lambda-gui-<version>-linux-amd64.tar.gz`（内含 `lambda-gui`；运行需要 GTK3 + WebKit2GTK 4.1 系统库）
   - macOS：`lambda-gui-<version>-darwin-arm64.tar.gz`、`lambda-gui-<version>-darwin-amd64.tar.gz`
   - 产物均未签名、未公证，Windows/macOS 首次运行可能需要在系统设置中允许。
5. **release**
   - 下载全部产物；
   - 生成 `SHA256SUMS`（`sha256sum`）；
   - 使用 `actions/attest-build-provenance` 为产物生成构建来源证明；
   - 通过 `gh release create` 创建 GitHub Release，标题为 `Lambda <tag>`，说明来自 `release-notes.md`；预发布标签自动附加 `--prerelease`；
   - 不存在任何签名证书或密钥配置。

## 产物命名

```text
lambda-0.1.0-linux-amd64.tar.gz
lambda-0.1.0-linux-arm64.tar.gz
lambda-0.1.0-windows-amd64.zip
lambda-0.1.0-darwin-amd64.tar.gz
lambda-0.1.0-darwin-arm64.tar.gz
lambda-gui-0.1.0-windows-amd64.zip
lambda-gui-0.1.0-linux-amd64.tar.gz
lambda-gui-0.1.0-darwin-arm64.tar.gz
lambda-gui-0.1.0-darwin-amd64.tar.gz
SHA256SUMS
```

## 桌面端自动更新的发布契约

桌面端通过 GitHub API `GET /repos/jeanhua/lambda/releases/latest` 获取最新版本，因此发布时需保持以下约定：

- 自动更新只接受**正式 Release**（非 draft、非 prerelease）；预发布版本不会被自动更新选中。
- 桌面端按 `lambda-gui-<version>-<goos>-<goarch>.zip`（Windows）或 `.tar.gz`（其他平台）选择更新包，其中 `<version>` 为标签去掉前缀 `v`；工作流中的产物命名必须保持不变。
- 更新包必须包含可执行文件 `lambda-gui.exe`（Windows）或 `lambda-gui`（其他平台），可在压缩包根目录或子目录中。
- Release 必须附带 `SHA256SUMS`，且其中包含对应更新包的 SHA-256 记录；缺少校验文件或条目时桌面端会拒绝自动更新并提示手动下载。
- 更新下载复用 `internal/fetch`，自动遵循系统代理与 `LAMBDA_GITHUB_PROXY` 镜像配置。

## 本地复现构建

```bash
# CLI（宿主平台）
make build-cli VERSION=v0.1.0

# CLI 交叉编译示例
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags="-s -w -X main.version=v0.1.0 -X main.commit=$(git rev-parse HEAD) -X main.buildDate=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -o build/bin/lambda-linux-amd64 ./cmd/lambda

# GUI（生产模式；Windows 使用 -H windowsgui）
go build -tags production -trimpath \
  -ldflags="-s -w -H windowsgui -X main.version=v0.1.0 -X main.commit=$(git rev-parse HEAD) -X main.buildDate=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -o build/bin/lambda-gui.exe ./cmd/lambda-gui
```

## 构建参数说明

- `-trimpath`：移除本地文件系统路径。
- `-ldflags="-s -w"`：省略符号表与 DWARF 调试信息，减小体积。
- `-H windowsgui`：Windows 下不弹出控制台窗口（仅 GUI 产物）。
- `-tags production`：Wails 生产模式，禁用开发者工具与调试行为。
- `purego,gtk3`（Linux GUI）与 `purego`（发布流水线中的 macOS GUI）：使用纯 Go 后端（`CGO_ENABLED=0`），无需 C 编译器/GTK 开发头文件；运行时加载 GTK3 + WebKit2GTK 4.1（或系统 WebKit 框架）。
- Windows 资源：`cmd/lambda-gui/wails_windows_{amd64,arm64}.syso` 由 `wails3 generate syso` 生成，包含应用图标、`asInvoker` 清单、DPI 感知与版本信息，仅在 Windows 目标构建时嵌入。
- 不使用 UPX 压缩（易触发杀毒软件误报并影响校验和/签名）。
- 不盲目统一设置 `CGO_ENABLED=0`：CLI 交叉编译与发布流水线中的 GUI 使用 `CGO_ENABLED=0`（GUI 配合 purego 标签）；本地 macOS `make build-gui` 默认使用 `production` 标签与系统工具链（cgo）构建。

## 故障排查

- **`发布检查未通过`**：按 `make release-check VERSION=vX.Y.Z` 输出的失败项补齐对应元数据；如提示 `.syso` 内嵌版本不一致，运行 `make syso` 重新生成并提交。
- **`CHANGELOG.md 缺少版本条目`**：确认 `CHANGELOG.md` 中存在 `## [x.y.z] - YYYY-MM-DD` 且已合并到触发标签的提交。
- **`Release 已存在`**：发布流水线不会覆盖已发布的 Release。如确需重发，请先手动删除该 Release（标签保留或删除后重推），再重新触发。
- **Linux GUI 构建失败**：确认使用 `-tags production,purego,gtk3` 且 `CGO_ENABLED=0`。
- **预发布标记错误**：标签中含 `-` 即视为预发布（如 `v0.2.0-beta.1`）。
