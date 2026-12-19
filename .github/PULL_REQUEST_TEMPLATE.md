## 变更说明

<!-- 简要说明这个 PR 做了什么、为什么需要它。关联 Issue：Fixes #123 -->

## 变更类型

- [ ] 缺陷修复
- [ ] 新功能
- [ ] 新工具链 Provider
- [ ] 文档 / 构建 / CI
- [ ] 重构（不改变行为）

## 验证方式

<!-- 列出你执行过的命令及结果，例如 make verify / make build / 界面截图 -->

- [ ] `make verify` 通过（gofmt、`go vet ./...`、`go test ./...`）
- [ ] `make build` 通过（CLI 与 GUI）
- [ ] 如涉及前端改动，已附深色/浅色主题截图，并确认 `node --test frontend/tests/` 通过
- [ ] 新功能包含单元测试；测试不访问外网、不修改真实用户环境

## 检查清单

- [ ] 写操作遵循 Plan → Preview → Apply → Verify；检测/计划阶段保持只读
- [ ] 破坏性操作已标记 `Destructive`，写入前有快照/备份或回滚路径
- [ ] 用户可见文本为中文优先，未泄露敏感信息
- [ ] 如新增依赖或第三方资源，已更新 `NOTICE` 并说明理由
- [ ] 如影响用户行为，已更新 README / docs / CHANGELOG 的 `[Unreleased]` 部分
