# 2026-12-16 性能实验合同

## 固定条件

- 基线 revision：`061ab18`（完整哈希由原始命令与 Git 记录确定）。
- 环境：Windows amd64，Intel Core Ultra 5 125H，Go 1.26.11（GOTOOLCHAIN=auto）；仅本机开发环境，不外推生产容量。
- 微基准：每侧每个 workload 10 个 `-count` 样本，`-benchtime=1s`，保存原始输出；语义通过后做基线/候选交错复测。profiler 不进入最终比较。
- 统计：`benchstat -confidence 0.95`。改善率为 `(baseline-candidate)/baseline`，正值表示改善；改善区间的下界必须越过预登记门槛。
- 无效条件：测试/构建失败、workload 或参数变化、样本文件缺项、并行运行其他高负载测量。预算内不能裁决时标记 REMEASURE，不延长到“跑出好结果”。
- 结论边界：只裁决下述微基准边界，不换算端到端延迟、生产吞吐或容量收益。

## M1：HTTP 指标行直接追加与缓冲复用

- 单变量：仅把 `render` 的 HTTP 序列逐行 `fmt.Fprintf` 改为可复用行缓冲 + `strconv` 追加；排序、标签转义、计数读取和其余指标不变。
- workload：`BenchmarkRender/http_series_128`，固定 128 个 GET/OK 路由序列。
- 主门槛：`ns/op` 改善的 95% 区间下界 >20%；`B/op` 改善的 95% 区间下界 >50%。
- guards：`http_series_0` 的 `B/op`、`allocs/op` 不增加，耗时不出现超过 5% 的显著退化；HTTP 输出逐字节保持既定 HELP/TYPE、Path→Method→Status 排序、Go/Prometheus 字符串引用和计数值。
- oracle：`TestRenderHTTPSeriesSorted` 同时覆盖同 Path 多 Method/Status；反向排序 mutant 必须失败。
- 恢复：候选提交单独存在，失败即还原 `metrics.go` 的 HTTP 格式化段。

## C1：明文字符长度只扫描一次

- 单变量：仅把 `validPlainContentLength` 内两次 `len([]rune(raw))` 改为一次 `utf8.RuneCountInString(raw)`；调用方、正文存储和错误文案不变。
- workload：`BenchmarkValidPlainContentLength/ascii_1000` 与 `cjk_1000`，均为 1000 个字符且 maxLen=1000。
- 主门槛：两个 workload 的 `ns/op` 改善 95% 区间下界均 >20%。
- guards：`B/op` 与 `allocs/op` 不增加；空串、单 ASCII/CJK、边界、超长和非法 UTF-8 判定不变。
- oracle：`TestValidPlainContentLength`；把下界 `>=1` 改为 `>1` 的 mutant 必须失败。
- 恢复：候选提交单独存在，失败即还原该纯函数。
