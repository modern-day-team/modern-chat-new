# ModernChat 性能分析与优化报告（2026-12-16）

## 结论

本轮从 `origin/main`（`173d36cd1d4c59a262fd4c5baa9ef374f4fba5da`）建立性能基线，检查 WS 消息分发、Outbox、指标导出、会话列表/消息缓存和生产构建，并对两个局部候选执行语义门与同条件微基准比较。

- **ACCEPT：C1 明文字符长度只扫描一次。** 最终交错复测中，1000 个 ASCII 字符的校验中位耗时下降 **60.74%**，1000 个中文字符下降 **50.74%**，两侧均为 **0 B/op、0 allocs/op**。结论仅覆盖 `validPlainContentLength` 微基准，不代表整条消息发送链路同比例提速。
- **REJECT：M1 HTTP 指标行缓冲复用。** 128 条序列的耗时下降 25.39%、分配次数下降 94.32%，但 `B/op` 仅下降 8.07%，未达到采样前登记的 >50% 门槛，因此没有保留业务代码改动。原始样本和反证仍保留。
- **EVIDENCE_REQUIRED：消息幂等预查询。** 正常发送路径在唯一键回退之前还有一次 `ByClientMsg` 查询，存在减少一次数据库往返的候选；但本机 MySQL 未运行，无法验证重复消息、事务和真实 SQL/延迟，不列为已确认收益，也未修改。

完整门槛与受控条件见 [experiment-contract.md](2026-12-16/experiment-contract.md)，统计结果见 [comparison-c1-interleaved.txt](2026-12-16/comparison-c1-interleaved.txt) 和 [comparison-m1.txt](2026-12-16/comparison-m1.txt)。

## 版本身份与环境

| 项目 | 值 |
|---|---|
| 起点 | `origin/main` = `173d36cd1d4c59a262fd4c5baa9ef374f4fba5da` |
| 基线仪表 | `061ab182e08722e6edaa94cb0e0c3a73639d23d6` |
| C1 候选 | `5ac02a2b4984870a327d0a5e669b3d72e958c881` |
| 环境 | Windows amd64；Intel Core Ultra 5 125H；Go 1.26.11；Node 24.15.0 |
| 采样 | 每侧 10 个样本，`-benchtime=1s`；最终 C1 按奇偶轮交换 baseline/candidate 顺序 |
| 统计 | `benchstat -confidence 0.95`；原始样本未排序、未筛选 |

## 真实路径与已验证机制

### WS 明文发送与编辑

`server/internal/ws/dispatch.go` 的 `handleChat`、`handleEdit` 对明文做相同的字符数校验。原实现对同一字符串执行两次 `len([]rune(raw))`；当前 Go 编译器已消除该表达式的切片分配，但仍需扫描字符串。C1 改为一次 `utf8.RuneCountInString(raw)`，保留原有上下限与错误文案，调用方、正文内容和数据库写入不变。

语义测试覆盖空串、单 ASCII/CJK、边界、超长与非法 UTF-8。将下界从 `>=1` 故意改为 `>1` 后，单字符用例按预期失败，见 [mutant-c1.txt](2026-12-16/mutant-c1.txt)。

| workload | baseline 中位数 | candidate 中位数 | 改善 | 分配 |
|---|---:|---:|---:|---:|
| ASCII 1000 字符 | 926.9 ns/op | 363.9 ns/op | 60.74% | 两侧均 0 |
| 中文 1000 字符 | 7.160 µs/op | 3.527 µs/op | 50.74% | 两侧均 0 |

原始样本：[baseline](2026-12-16/interleaved-c1-baseline.txt) / [candidate](2026-12-16/interleaved-c1-candidate.txt)。恢复方式为还原 `validPlainContentLength` 函数体；该候选是独立提交，可单独 `git revert 5ac02a2`。

### Prometheus 指标导出

`server/internal/metrics/metrics.go` 的 `render` 对 HTTP 序列逐行使用 `fmt.Fprintf`。新增 `http_series_0` 与 `http_series_128` 基线后，128 条序列在 baseline 下为约 147.4 µs/op、405 allocs/op。

M1 实验将逐行格式化改为可复用行缓冲与 `strconv` 追加，输出顺序、引用和计数值测试通过，反向排序 mutant 也按预期失败（[mutant-m1.txt](2026-12-16/mutant-m1.txt)）。但总字节只从 72.74 KiB/op 降到 66.87 KiB/op，未达到预登记目标，所以 **REJECT 并已还源**。精确补丁保存在 [rejected-m1.patch](2026-12-16/rejected-m1.patch)，Git blob 哈希为 `213afc36b8c4a2d0ed1696d1ddbb616b169330f5`。新增的无业务风险的输出测试与有数据量 benchmark 保留为后续实验基线。

### 已有优化与本轮未改动范围

- WS `Hub.ToUsers` 已复用消息 payload、按 64 分片查找连接；Outbox 已有 50 条租约批次、200 收件人分块和至少一次投递语义。本轮没有生产并发/故障数据，不调整这些可靠性边界。
- 前端已有 800 条消息缓存、DynamicScroller 虚拟列表、会话列表直接字符串比较、Agent 60ms 合并、媒体与后台按需加载。本轮未发现可在无语义风险和可比测量条件下直接接受的额外前端改动。
- 聊天前端生产构建通过：`ChatLayout` JS 123.63 kB（gzip 33.10 kB），`vendor` 177.20 kB（gzip 65.04 kB），`AdminView` 384.27 kB（gzip 95.33 kB，懒加载）；全量预压缩产物 1926.3 kB，gzip 551.7 kB，Brotli 481.5 kB。官网构建通过，入口 35.16 kB（gzip 15.52 kB），vue-vendor 158.88 kB（gzip 58.09 kB）。这些是产物尺寸，不是 LCP/INP 实测。

## 回归结果

已通过：

- `gofmt` 无差异、`go vet ./...`、`go test -count=1 ./...`（后端全部包）。
- 聊天前端 `vue-tsc --build`、Oxlint、ESLint、**23 个测试文件 / 198 个测试**、生产构建与预压缩。
- 官网 Oxlint、ESLint、生产构建与预压缩。
- 插件市场同步检查（9 个插件）、跨端契约指纹/版本/WS 帧检查、官网文档同步检查（24 个映射、20 个文档链接）。
- 版本基准 0.13.2；两个 package、两个 lock 与 `website/src/links.ts` 五处一致。当前环境无 Git Bash，因此按 `scripts/check-version.sh` 的同等规则用 PowerShell 核对，未声称原 shell 脚本已执行。

未覆盖/限制：

- `go test -tags integration ./tests/integration/` 因 `127.0.0.1:3306` 拒绝连接而失败，原因是 MySQL 不可用；没有把集成测试记为通过或跳过，也没有为跑分启动系统服务。
- 未运行 k6、Lighthouse 或真实 RUM；生产 SQL、CPU、RSS、LCP/INP 与并发容量仍需目标环境数据。
- 本轮没有新增自动 CI 性能阈值；可执行回归守卫是语义测试、固定 workload 微基准、原始样本与预登记 benchstat 门槛。

## 重放命令

在仓库根目录执行：

```powershell
# C1 语义与微基准
go -C server test -count=1 -run TestValidPlainContentLength ./internal/ws
go -C server test -run '^$' -bench 'BenchmarkValidPlainContentLength/(ascii_1000|cjk_1000)$' -benchmem -benchtime=1s -count=10 ./internal/ws

# 指标导出基线
go -C server test -count=1 -run TestRenderHTTPSeriesSorted ./internal/metrics
go -C server test -run '^$' -bench 'BenchmarkRender/http_series_(0|128)$' -benchmem -benchtime=1s -count=10 ./internal/metrics

# 重算最终交错样本的统计（输入路径相对 go -C 后的 server/）
go -C server run golang.org/x/perf/cmd/benchstat@latest -confidence 0.95 ../tests/performance/2026-12-16/interleaved-c1-baseline.txt ../tests/performance/2026-12-16/interleaved-c1-candidate.txt
```

后续优先级最高的是在有 MySQL 的隔离环境对幂等预查询做 A/B：固定正常发送、顺序重试、并发重试和唯一键冲突矩阵，同时比较 SQL 次数、事务结果、消息/收件箱/Outbox 内容与端到端延迟；在这些证据闭合前不应直接删除预查询。
