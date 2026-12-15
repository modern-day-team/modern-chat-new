#!/usr/bin/env node
/**
 * Agent SLO 客户端基准：对运行中的 ModernChat 连续触发 N 次 agent.invoke，
 * 统计「发送 → 首个 agent_delta」与「发送 → agent_end/agent_error」的 P50/P95/P99，
 * 并打印 /api/metrics 里的 modernchat_agent_slo_*。
 *
 * 需要：已登录 token、一个已绑定 Agent 的会话、Agent 的 rate_per_min 足够大。
 * 用法：
 *   BASE_URL=http://127.0.0.1:8080 TOKEN=<jwt> CONV_ID=2 AGENT_ID=1 N=5 \
 *     node scripts/agent-slo-bench.mjs
 *
 * 说明：会在会话里留下 prompt/回复消息；建议用专门的测试会话。
 */
const base = (process.env.BASE_URL || 'http://127.0.0.1:8080').replace(/\/$/, '')
const token = process.env.TOKEN || ''
const convId = Number(process.env.CONV_ID || 0)
const agentId = Number(process.env.AGENT_ID || 0)
const n = Math.max(1, Math.min(50, Number(process.env.N || 5)))
const gapMs = Math.max(0, Number(process.env.GAP_MS || 10000))
if (!token || !convId || !agentId) {
  console.error('缺少 TOKEN / CONV_ID / AGENT_ID')
  process.exit(1)
}

const wsUrl = base.replace(/^http/, 'ws') + '/ws?token=' + encodeURIComponent(token)
const ws = new WebSocket(wsUrl)

const results = []
let pending = null

function percentile(values, p) {
  if (!values.length) return NaN
  const sorted = [...values].sort((a, b) => a - b)
  const idx = Math.min(sorted.length - 1, Math.ceil((p / 100) * sorted.length) - 1)
  return sorted[idx]
}

function finishRun(run, firstMs, totalMs, status) {
  if (pending && pending.clientMsgId === run.clientMsgId) {
    const p = pending
    pending = null
    clearTimeout(p.timer)
    results.push({ firstMs, totalMs, status })
    p.resolve()
  }
}

ws.addEventListener('message', (ev) => {
  let frame
  try {
    frame = JSON.parse(String(ev.data))
  } catch {
    return
  }
  if (!pending) return
  const p = pending
  if (frame.type === 'agent_start' && frame.clientMsgId === p.clientMsgId) {
    p.runId = frame.runId
  }
  if (frame.type === 'agent_delta' && p.runId && frame.runId === p.runId && p.firstAt === 0) {
    p.firstAt = performance.now()
  }
  if ((frame.type === 'agent_end' || frame.type === 'agent_error') && p.runId && frame.runId === p.runId) {
    const now = performance.now()
    finishRun(
      { clientMsgId: p.clientMsgId },
      p.firstAt ? p.firstAt - p.sentAt : NaN,
      now - p.sentAt,
      frame.type === 'agent_end' ? 'done' : 'error',
    )
  }
  if (frame.type === 'error' && frame.clientMsgId === p.clientMsgId) {
    const now = performance.now()
    finishRun({ clientMsgId: p.clientMsgId }, NaN, now - p.sentAt, 'rejected')
  }
})

function runOnce(i) {
  return new Promise((resolve) => {
    const clientMsgId = `bench-${Date.now()}-${i}`
    const timer = setTimeout(() => {
      if (pending && pending.clientMsgId === clientMsgId) {
        pending = null
        results.push({ firstMs: NaN, totalMs: 60000, status: 'timeout' })
        resolve()
      }
    }, 60_000)
    pending = {
      clientMsgId,
      runId: 0,
      sentAt: performance.now(),
      firstAt: 0,
      timer,
      resolve,
    }
    ws.send(
      JSON.stringify({
        type: 'agent.invoke',
        convId,
        agentId,
        clientMsgId,
        content: `SLO 基准第 ${i + 1} 次，请简短回复。`,
      }),
    )
  })
}

async function main() {
  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve, { once: true })
    ws.addEventListener('error', reject, { once: true })
  })
  for (let i = 0; i < n; i++) {
    await runOnce(i)
    if (i < n - 1 && gapMs) await new Promise((r) => setTimeout(r, gapMs))
  }
  ws.close()

  const first = results.map((r) => r.firstMs).filter((v) => Number.isFinite(v))
  const total = results.map((r) => r.totalMs).filter((v) => Number.isFinite(v))
  const ok = results.filter((r) => r.status === 'done').length
  console.log(`runs=${n} done=${ok} errors=${n - ok}`)
  console.log(
    `first_delta_ms p50=${percentile(first, 50).toFixed(1)} p95=${percentile(first, 95).toFixed(1)} p99=${percentile(first, 99).toFixed(1)}`,
  )
  console.log(
    `run_total_ms  p50=${percentile(total, 50).toFixed(1)} p95=${percentile(total, 95).toFixed(1)} p99=${percentile(total, 99).toFixed(1)}`,
  )
  for (const r of results) {
    console.log(`  ${r.status} first=${Number.isFinite(r.firstMs) ? r.firstMs.toFixed(1) : '-'} total=${r.totalMs.toFixed(1)}`)
  }

  const headers = {}
  if (process.env.METRICS_TOKEN) headers.Authorization = `Bearer ${process.env.METRICS_TOKEN}`
  try {
    const res = await fetch(`${base}/api/metrics`, { headers })
    const text = await res.text()
    console.log('\n/api/metrics agent_slo:')
    for (const line of text.split('\n')) {
      if (line.includes('modernchat_agent_slo_')) console.log(line)
    }
  } catch (e) {
    console.log(`metrics fetch failed: ${e.message}`)
  }
}

main().catch((e) => {
  console.error(e)
  process.exit(1)
})