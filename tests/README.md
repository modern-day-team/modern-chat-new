# 测试入口

> 本目录只放跨仓库测试说明；实际测试与源码同目录同包，避免测试代码与业务代码分离后失联。

## 测试位置

| 类型 | 位置 | 运行方式 |
|---|---|---|
| 后端单测 | `server/internal/**/*_test.go`（与被测包同目录） | `cd server && go test ./...` |
| 后端微基准 | `server/internal/**/*_bench_test.go` | `cd server && go test -run '^$' -bench . -benchmem ./internal/middleware ./internal/metrics ./internal/ws` |
| WS 压测/故障注入 | `scripts/baseline-ws.k6.js`（k6 ≥ 0.50，独立压测机） | `K6_WS_URL=... K6_TOKEN=... k6 run scripts/baseline-ws.k6.js`，详见运维手册 §6.1 |
| 后端集成 | `server/tests/integration/`（`//go:build integration`） | `cd server && DB_DSN=... go test -tags integration ./tests/integration/` |
| 前端单测 | `web/src/**/*.test.ts`（Vitest + happy-dom） | `cd web && npm test` |
| 契约校验 | `scripts/check-contracts.mjs` | `node scripts/check-contracts.mjs --check` |
| 文档校验 | `website/scripts/check-docs-sync.mjs` | `node website/scripts/check-docs-sync.mjs` |

## 约定

1. **测试跟源码走**：Go 用同包 `_test.go`，前端用同目录 `.test.ts`；不为测试单独建镜像目录。
2. **集成测试必须 fail-fast**：CI 提供 `DB_DSN` 或 `CI` 时连不上数据库直接失败；本地无库需显式 `MC_ALLOW_DB_SKIP=true` 才允许 SKIP。
3. **不测实现细节**：优先测纯函数、状态机与契约边界；handler 的业务规则应下沉 service 后单测，HTTP 层靠集成测试。
4. **CI 入口**：`.github/workflows/ci.yml` 的 `repo` / `server` / `web` / `website` 四个任务；任何一项红即视为不可合并。
