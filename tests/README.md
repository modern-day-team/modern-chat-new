# ModernChat 测试项目

本测试项目基于 **Modernchat-new** 的现有技术栈（Go 1.26 后端 + Vue 3 / Vitest 前端），
为核心纯逻辑模块补充单元测试，覆盖**核心功能、边界情况、异常场景**。

测试文件与被测代码**同目录同包**（Go 惯例），前端沿用既有 `.test.ts` 约定。
**本批测试仅新增测试文件与说明文档，未改动被测业务代码**；同批次的健壮性修复与重构收敛单独记录于 CHANGELOG。

---

## 一、技术栈与依赖

| 端 | 技术 | 测试框架 | 依赖来源 |
|---|---|---|---|
| 后端 | Go 1.26（Gin / GORM / gorilla/websocket） | `go test`（标准库） | 已存在于 `server/go.mod`，**无需新增依赖** |
| 前端 | Vue 3 + TypeScript | Vitest + happy-dom | 已存在于 `web/package.json`，**无需新增依赖** |

> 所有被测模块均为**纯逻辑、无外部依赖**（不连 MySQL / Redis / 网络），
> 因此测试可离线、快速、稳定运行，测试之间相互独立。

---

## 二、目录结构

测试文件直接放在被测源码旁，结构与源码一致：

```
Modernchat-new/
├── server/internal/
│   ├── textutil/
│   │   └── textutil_test.go          # TruncateRunes 字符截断
│   ├── store/
│   │   └── secretbox_test.go         # SecretBox AES-256-GCM 加解密
│   ├── plugin/
│   │   └── validhost_test.go         # ValidHost 域名白名单（SSRF 防护）
│   ├── middleware/
│   │   └── ratelimit_flow_test.go    # RateLimit 限流中间件 / KeyByIP / KeyByUID
│   └── config/
│       └── config_bool_test.go       # TurnEnabled / LegacyEnabled / SSOEnabled / AIEnabled
└── web/src/
    ├── composables/
    │   └── localCache.test.ts        # formatBytes 字节格式化
    └── core/network/
        └── http.test.ts              # REST 客户端：URL 构建 / 鉴权 / 错误归一 / 401
```

---

## 三、覆盖范围

### 后端（Go）

| 被测模块 | 覆盖维度 |
|---|---|
| `textutil.TruncateRunes` | 核心截断（ASCII/中文/emoji 混排）、边界（长度等于/小于 n）、异常（空串、n≤0）、UTF-8 完整性回归 |
| `store.SecretBox` | 加解密往返、随机 nonce 不重复、空明文、异常（空主密钥、非法 base64、密文过短、错误主密钥、篡改密文） |
| `plugin.ValidHost` | 合法域名、通配子域、长度边界（253/254）、异常（IP 字面量、localhost/local、非法字符、空串、纯 `*`） |
| `middleware.RateLimit` | 放行、限流命中 429、不同 key 独立、`KeyByIP`、`KeyByUID`（有/无用户、ID=0 边界） |
| `config` 布尔判定 | `TurnEnabled`、`LegacyEnabled`、`SSOEnabled`、`AIEnabled` 的齐全启用、缺项禁用、纯空白异常 |

### 前端（Vitest）

| 被测模块 | 覆盖维度 |
|---|---|
| `localCache.formatBytes` | B/KB/MB/GB 核心档位、档位边界（恰好进位）、异常（0、NaN）、小数 |
| `http` 客户端 | `ApiError`、`getToken/setToken`、URL 构建（query 拼接/跳过空值/类型字符串化）、Bearer 鉴权头、skipAuth、成功响应、失败归一（带/不带 error 字段、非 JSON body）、网络异常、401 处理（清 token/触发回调/skipAuth 豁免） |

---

## 四、运行命令

### 后端

```bash
# 进入后端目录
cd Modernchat-new/server

# 运行全部单元测试
go test ./internal/...

# 只运行本次新增的测试包
go test ./internal/textutil/ ./internal/store/ ./internal/plugin/ ./internal/middleware/ ./internal/config/

# 带覆盖率
go test ./internal/... -cover
```

### 前端

```bash
# 进入前端目录
cd Modernchat-new/web

# 运行全部单元测试
npx vitest run

# 只运行本次新增的测试文件
npx vitest run src/composables/localCache.test.ts src/core/network/http.test.ts

# 监听模式（开发时）
npx vitest
```

> 前端测试需要 `node_modules`（`web/package.json` 中已声明 vitest 与 happy-dom）。
> 若未安装，先执行 `npm install`。

---

## 五、测试规范

- **命名规范**：测试文件以 `_test.go` / `.test.ts` 结尾；测试函数以 `Test` / `describe`+`it` 组织，名称表达「被测对象 + 预期行为」。
- **断言明确**：每个用例聚焦单一行为，使用精确断言（`t.Fatalf` / `expect().toBe`），失败信息包含实际值与期望值。
- **测试独立**：每个测试自建被测对象，无跨用例共享状态；涉及全局状态（环境变量、localStorage、fetch）的用例均在 `setup`/`beforeEach` 中隔离并 `cleanup` 还原。
- **不修改业务代码**：所有测试仅新增，未改动任何生产源码。

---

## 六、验证结果

- 后端：`go build ./...`、`go vet ./...`、`go test ./internal/...` 全部通过。
- 前端：`npm run type-check`、`npx vitest run` 全部通过（14 个测试文件 / 115 个用例，含既有用例，无回归）。
