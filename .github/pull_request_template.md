<!--
PR 标题请使用 Conventional Commits（中文描述），例如：
  feat(web): 会话列表支持按未读筛选
  fix(server): 修正上传接口的 MIME 校验
它会成为 Squash 合并后的最终提交信息。
-->

## 改了什么 / 为什么

<!-- 具体改动、背景与动机；一个 PR 只做一件事。 -->

## 关联 Issue

<!-- 例：Closes #123；没有则写「无」。 -->

## 改动类型

- [ ] 缺陷修复
- [ ] 新功能
- [ ] 重构 / 性能优化
- [ ] 文档
- [ ] 构建 / CI / 部署
- [ ] 插件示例

## 影响范围

- [ ] `server/`
- [ ] `web/`
- [ ] `website/`
- [ ] `docs/` / `CHANGELOG.md`
- [ ] `plugins/`
- [ ] `scripts/` / `deploy/`

## 验证方式

<!-- 贴出实际执行的命令与结果；UI 改动请附亮色 / 暗色截图。 -->

```bash
# 例：
# cd server && go vet ./... && go test ./...
# cd web && npm run type-check && npm test && npx oxlint . && npx eslint .
```

## 接口 / 数据库 / 迁移

<!--
无则写「无」。
有接口变更请说明已更新 docs/backend/后端需求规格.md 与 web/src/types/proto.ts；
有表结构变更请说明 server/migrations/ 与 AutoMigrate 均已处理。
-->

## 自检清单

- [ ] `gofmt -l .` 无输出，`go vet ./...`、`go test ./...` 通过（改动后端时）
- [ ] `npm run type-check`、`npm test`、`npx oxlint . && npx eslint .`、`npm run build` 通过（改动前端时）
- [ ] `npm run type-check`、`npx oxlint . && npx eslint .`、`npm run build` 通过（改动官网时）
- [ ] 文档与代码同一次提交；用户可见变更已写入 `CHANGELOG.md` 的 `[未发布]`
- [ ] 新增 / 修改文档已运行 `website/scripts/sync-docs.ps1`（或 `.sh`），英文镜像已对应更新
- [ ] 新增示例插件已运行 `node scripts/sync-plugins.mjs`
- [ ] `sh scripts/check-version.sh`、`node scripts/check-contracts.mjs --check`、`node scripts/sync-plugins.mjs --check`、`node website/scripts/check-docs-sync.mjs` 通过（涉及版本 / 契约 / 插件 / 文档时）
- [ ] 未提交密码、令牌、Cookie、服务器地址、真实用户数据等敏感信息
- [ ] 已阅读并遵守 `CONTRIBUTING.md` 与 `CODE_OF_CONDUCT.md`
- [ ] 涉及安全问题时，已通过 `SECURITY.md` 的私密渠道与维护者沟通