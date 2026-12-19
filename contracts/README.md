# contracts/ — 跨端契约金样本

本目录是 ModernChat 跨端契约的**机器可读唯一真源**，配套 `docs/architecture/项目组架构与集成.md` §3。客户端（desktop / mobile）测试直接消费这里的金样本，断言「解析口径与主仓库一致」。

| 文件 | 内容 |
|---|---|
| `ws-frames.json` | WS 帧 `ClientFrame` / `ServerFrame` 金样本（真源 `web/src/types/proto.ts`） |
| `rest-samples.json` | 关键 REST 响应金样本（真源 `docs/backend/后端需求规格.md` §3） |
| `ws-frames.schema.json` | WS 帧的 JSON Schema（draft 2020-12）：逐帧 `oneOf` + `type` 常量判别，`additionalProperties: false` |
| `*.json.sha256` | 主仓库侧 LF 归一化指纹；根目录 `scripts/check-contracts.mjs` 生成并在 CI 只读校验 |

## 三层校验各管什么

| 位置 | 命令 | 管什么 | 跑在哪 |
|---|---|---|---|
| 指纹 | `node scripts/check-contracts.mjs --check` | 帧名与 `proto.ts` 对齐、版本一致、指纹未漂移 | `repo` job（无 npm 依赖） |
| 结构 | `npm run check:contracts`（`web/scripts/check-contracts-schema.mjs`） | 每条样本逐帧校验字段类型、必填、枚举、多余字段、时间格式 | `web` job（有 `npm ci`） |
| 消费方 | 各端自己的测试 | 解析口径与主仓库一致 | desktop / mobile 的 CI |

结构校验放在 `web` job 而不是 `repo` job，是因为它依赖 `ajv`；`repo` job 刻意不装 npm 依赖，保持「几十秒跑完」的定位。

**注意 `read` / `typing` / `recall` / `reaction` 四个 type 在两个方向形状不同**（客户端不带 `userId`，服务端带）。schema 里因此用 `C_` / `S_` 前缀把两侧定义分开——共用一个命名空间会互相覆盖，这一点是接入 schema 时第一轮校验就报出来的。

## 同步规则

1. **只改主仓库**：修改契约先改《后端需求规格》→ 再改金样本与 `proto.ts` → 运行 `node scripts/check-contracts.mjs` 刷新指纹 → 最后复制到两端副本；
2. **两端副本与指纹**：
   - desktop：复制 `ws-frames.json` → `Modernchat-desktop/contracts/`，指纹写入同目录 `ws-frames.sha256`；
   - mobile：复制 `ws-frames.json` → `Modernchat-mobile/test/fixtures/contracts/ws_frames.json`，指纹写入同目录 `ws_frames.sha256`；
   - 指纹生成（Windows PowerShell）：`Get-FileHash -Algorithm SHA256 <文件>`，写入 `<hash>  <文件名>` 两空格格式；
3. **CI 校验**：主仓库 CI 跑 `node scripts/check-contracts.mjs --check`（指纹 + 版本 + WS 帧与 `proto.ts` 同步），两端 CI 各跑一步 `sha256sum -c`；副本被本地手改而指纹未更新会直接挂 CI——防止契约悄悄漂移；
4. **改协议的顺序**：`proto.ts` → `ws-frames.json` 样本 → `ws-frames.schema.json` → `node scripts/check-contracts.mjs`（刷新指纹）→ 复制两端副本。schema 是结构约束而非真源，**不要**只改 schema 不改 `proto.ts`——CI 的逐帧校验能发现样本与 schema 不一致，但发现不了 `proto.ts` 与 schema 不一致，那一步靠代码评审；
5. **破坏性变更**：金样本只增不改语义；变更已有字段须走版本协商（`GET /api/client/version` 提高最低版本）并在两端 CHANGELOG 同步记录。

## 消费方

- desktop：`src/core/network/ws.test.ts`（Vitest 读取 `../../contracts/ws-frames.json`）
- mobile：`shared/src/androidUnitTest/kotlin/com/modernchat/mobile/ContractFramesTest.kt`（Kotlin/JVM 读取 `test/fixtures/contracts/ws_frames.json` 并校验 `ws_frames.sha256`；运行 `.\gradlew.bat :shared:testDebugUnitTest`）。早期文档中的 `test/contract_frames_test.dart` 是旧 Flutter 方案，已随仓库转为 Kuikly/KMP 而失效。
