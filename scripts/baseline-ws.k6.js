/*
 * ModernChat WS 性能基线脚本（k6，需 k6 >= 0.50）。
 *
 * 目的：在**单实例**部署上建立可证伪的性能基线，而不是宣称某个容量数字。
 * 三个场景分别对应提案里的关键指标：
 *   1. steady_ping  —— 稳态心跳 RTT：连接数爬坡时 p95/p99 是否随并发恶化。
 *   2. reconnect    —— 重连惊群：所有 VU 同时断开再重连，观察握手 QPS 峰值与恢复时延。
 *   3. drain        —— 服务端优雅停机（Hub.Close 发 1001）：客户端能否按退避快速重连。
 *
 * 运行（本机未装 k6，需在压测机执行；不要在生产的唯一实例上跑）：
 *   K6_WS_URL='wss://your-host/ws?platform=k6&clientType=Chrome&appVersion=0.15.0' \
 *   K6_TOKEN='<已登录用户的 JWT>' \
 *   k6 run --vus 100 --duration 2m scripts/baseline-ws.k6.js
 *   万级连接：K6_VUS=10000 K6_START_VUS=50 k6 run ...（需分布式来源 IP）
 *
 * 说明：
 *   - WS 握手校验 JWT（query 无 token 时读 mc_auth cookie）。这里用 query token 便于
 *     脚本注入；若你的部署禁用 query token，请改用 k6 的 cookies 选项携带 mc_auth。
 *   - 帧类型遵循 contracts/ws-frames.json：ping 为合法上行帧，pong 为下行应答。
 *   - 服务端指标从 /api/metrics 抓取（需 METRICS_TOKEN）：goroutines / heap /
 *     db_pool_wait_count_total / outbox_oldest_pending_age_seconds 是本脚本的配套观测面。
 *   - 本脚本只发 ping（不写库），用于测连接与帧处理热路径；消息吞吐基线请配合
 *     真实业务压测与 scripts/coverage.sh 的 SQL 计数，避免把「不落库的 RTT」当消息容量。
 */

import ws from 'k6/ws'
import { check, sleep } from 'k6'
import { Trend, Counter, Rate } from 'k6/metrics'

const rtt = new Trend('ws_ping_rtt_ms', true)
const reconnects = new Counter('ws_reconnect_total')
const handshakeOk = new Rate('ws_handshake_ok')

const BASE = __ENV.K6_WS_URL || 'ws://127.0.0.1:8080/ws'
const TOKEN = __ENV.K6_TOKEN || ''
const SCENARIO = __ENV.K6_SCENARIO || 'steady_ping'
// 目标并发：单机回环受 maxConnsPerIP=50 / maxConnsPerUser=8 限制，1 万连接需要
// 压测机侧使用多来源 IP（或直接换用 server/cmd/wsbench 的 XFF 模式）。
const VUS = Number(__ENV.K6_VUS || 100)
const START_VUS = Number(__ENV.K6_START_VUS || (SCENARIO === 'reconnect' ? 50 : 1))
const TOKEN_Q = TOKEN ? `&token=${encodeURIComponent(TOKEN)}` : ''
const URL = BASE.includes('?') ? `${BASE}${TOKEN_Q}` : `${BASE}?${TOKEN_Q}`

export const options = {
  scenarios: {
    [SCENARIO]: {
      executor: 'ramping-vus',
      startVUs: START_VUS,
      stages: [
        { duration: '30s', target: VUS },
        { duration: '1m', target: VUS },
        { duration: '20s', target: 0 },
      ],
    },
  },
  thresholds: {
    ws_handshake_ok: ['rate>0.95'],
    ws_ping_rtt_ms: ['p(95)<500'],
  },
}

function connectAndPing() {
  let sentAt = 0
  const res = ws.connect(URL, {}, function (socket) {
    handshakeOk.add(true)
    socket.on('open', () => {
      sentAt = Date.now()
      socket.send(JSON.stringify({ type: 'ping' }))
    })
    socket.on('message', (raw) => {
      let frame
      try {
        frame = JSON.parse(raw)
      } catch {
        return
      }
      if (frame.type === 'pong' && sentAt > 0) {
        rtt.add(Date.now() - sentAt)
        sentAt = 0
        if (SCENARIO === 'reconnect') {
          reconnects.add(1)
          // 断线再连：模拟提案里的「重连惊群」路径，采集握手恢复成本
          socket.close()
          setTimeout(() => connectAndPing(), 1000 + Math.random() * 2000)
        }
      }
    })
    socket.on('error', () => handshakeOk.add(false))
    socket.setInterval(() => {
      if (sentAt === 0) {
        sentAt = Date.now()
        socket.send(JSON.stringify({ type: 'ping' }))
      }
    }, 5000)
    socket.on('close', () => {
      if (SCENARIO === 'drain') {
        reconnects.add(1)
        setTimeout(() => connectAndPing(), 1000 + Math.random() * 2000)
      }
    })
  })
  check(res, { 'ws handshake 101': (r) => r && r.status === 101 })
}

export default function () {
  connectAndPing()
  sleep(1)
}
