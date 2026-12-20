import { describe, expect, it } from 'vitest'

import { isServerMessage, mergeServerMessages, type MergeHooks } from './messageMerge'
import type { Message } from '@/types/proto'

function msg(id: number, extra: Partial<Message> = {}): Message {
  return {
    id,
    conversationId: 1,
    content: `m${id}`,
    msgType: 'text',
    createdAt: '2026-12-21T00:00:00Z',
    senderId: 7,
    ...extra,
  } as Message
}

/** 生产实现用 Map 索引（O(1)）；这里同样用 Map，避免用 find 把基准跑偏。 */
function hooksFor(list: readonly Message[]): MergeHooks {
  const byId = new Map(list.map((m) => [m.id, m] as const))
  const byClient = new Map(
    list.filter((m) => m.clientMsgId).map((m) => [m.clientMsgId as string, m] as const),
  )
  return {
    byId: (id) => byId.get(id),
    byClientId: (cid) => byClient.get(cid),
    applyIncoming: (existing, incoming) => {
      Object.assign(existing, incoming)
      existing.pending = false
    },
  }
}

const byClient = (list: readonly Message[]) => (cid: string) => list.find((m) => m.clientMsgId === cid)

/** 旧实现（重构前 mergeServerPage 的排序核心），仅用于对照：Set/Map 全表重建 + 全表 sort。 */
function mergeLegacy(list: readonly Message[], incoming: readonly Message[], maxCached: number): Message[] {
  const copy = list.map((m) => ({ ...m }))
  const knownIds = new Set(copy.map((m) => m.id))
  const map = new Map(copy.filter((m) => m.clientMsgId).map((m) => [m.clientMsgId as string, m] as const))
  for (const m of incoming) {
    if (knownIds.has(m.id)) continue
    const local = m.clientMsgId ? map.get(m.clientMsgId) : undefined
    if (local) Object.assign(local, m)
    else copy.push({ ...m })
  }
  copy.sort((a, b) => {
    const aServer = a.id > 0
    const bServer = b.id > 0
    if (aServer && bServer) return a.id - b.id
    if (aServer !== bServer) return aServer ? -1 : 1
    return 0
  })
  if (copy.length > maxCached) copy.splice(0, copy.length - maxCached)
  return copy
}

const ids = (list: readonly Message[]) => list.map((m) => m.id)

describe('mergeServerMessages 语义与旧实现一致', () => {
  const base = [msg(1), msg(2), msg(3), { ...msg(-101, { content: 'pending' }), pending: true } as Message]

  it('追加上升的新消息（最常见：实时帧）', () => {
    const incoming = [msg(4), msg(5)]
    const out = mergeServerMessages(base, incoming, hooksFor(base), 800)
    expect(ids(out.list)).toEqual([1, 2, 3, 4, 5, -101])
    expect(ids(mergeLegacy(base, incoming, 800))).toEqual(ids(out.list))
    expect(out.dropped).toEqual([])
    expect(out.ordered).toBe(true)
  })

  it('断线补齐：incoming id 落在已加载区间内也能按序插入', () => {
    const list = [msg(1), msg(5), msg(9)]
    const incoming = [msg(3), msg(7)]
    const out = mergeServerMessages(list, incoming, hooksFor(list), 800)
    expect(ids(out.list)).toEqual([1, 3, 5, 7, 9])
    expect(ids(mergeLegacy(list, incoming, 800))).toEqual(ids(out.list))
  })

  it('按 clientMsgId 确认本地 pending，并把它移入已落库段', () => {
    const pending = { ...msg(-5, { clientMsgId: 'c5' }), pending: true } as Message
    const list = [msg(1), msg(2), pending]
    const incoming = [msg(3, { clientMsgId: 'c5' })]
    const out = mergeServerMessages(list, incoming, hooksFor(list), 800)
    expect(out.resolved[0]?.existing).toBe(pending)
    expect(ids(out.list)).toEqual([1, 2, 3])
    expect(out.list[2]?.pending).toBe(false)
    expect(ids(mergeLegacy(list, incoming, 800))).toEqual(ids(out.list))
  })

  it('多端乱序回执（服务端 id 小于本地最大）退回整表排序但仍然有序', () => {
    const pending = { ...msg(-1, { clientMsgId: 'late' }), pending: true } as Message
    const list = [msg(10), msg(20), pending]
    const incoming = [msg(15, { clientMsgId: 'late' })]
    const out = mergeServerMessages(list, incoming, hooksFor(list), 800)
    expect(ids(out.list)).toEqual([10, 15, 20])
    expect(out.ordered).toBe(false)
  })

  it('同批重复 id 只处理一次（旧实现会插入两条）', () => {
    const list = [msg(1)]
    const out = mergeServerMessages(list, [msg(5), msg(5)], hooksFor(list), 800)
    expect(ids(out.list)).toEqual([1, 5])
    expect(out.resolved).toHaveLength(1)
  })

  it('超出上限时裁掉最旧的，并报告被裁项供调用方清索引', () => {
    const list = Array.from({ length: 5 }, (_, i) => msg(i + 1))
    const out = mergeServerMessages(list, [msg(6), msg(7)], hooksFor(list), 5)
    expect(ids(out.list)).toEqual([3, 4, 5, 6, 7])
    expect(ids(out.dropped)).toEqual([1, 2])
    expect(ids(mergeLegacy(list, [msg(6), msg(7)], 5))).toEqual(ids(out.list))
  })

  it('pending 始终排在已落库消息之后', () => {
    const list = [{ ...msg(-3, { clientMsgId: 'c3' }), pending: true } as Message]
    const out = mergeServerMessages(list, [msg(1)], hooksFor(list), 800)
    expect(ids(out.list)).toEqual([1, -3])
    expect(isServerMessage(out.list[0] as Message)).toBe(true)
  })

  it('直插到 pending 之后的正 id 消息不会被丢掉（其他写入口破坏前缀不变式）', () => {
    const pending = { ...msg(-7, { clientMsgId: 'c7' }), pending: true } as Message
    // 收到自己的回显时其他写入口直接 push 到末尾，形成「已落库 → pending → 已落库」
    const list = [msg(1), msg(2), pending, msg(3)]
    const out = mergeServerMessages(list, [msg(4)], hooksFor(list), 800)
    expect(ids(out.list)).toEqual([1, 2, 3, 4, -7])
    expect(out.list).toHaveLength(5)
  })

  it('前缀失序（推入了更旧的 id）退回整表排序，不硬套归并', () => {
    const list = [msg(1), msg(5), msg(3)]
    const out = mergeServerMessages(list, [msg(4)], hooksFor(list), 800)
    expect(ids(out.list)).toEqual([1, 3, 4, 5])
    expect(out.ordered).toBe(false)
  })

  it('已落库但本地索引缺项时按重复处理，不重复插入', () => {
    const list = [msg(1), { ...msg(9, { clientMsgId: 'c9' }) } as Message]
    // byId 查不到 9（模拟索引缺项），但 clientMsgId 命中已落库消息
    const hooks: MergeHooks = {
      byId: (id) => (id === 9 ? undefined : list.find((m) => m.id === id)),
      byClientId: byClient(list),
      applyIncoming: (existing, incoming) => Object.assign(existing, incoming),
    }
    const out = mergeServerMessages(list, [msg(9, { clientMsgId: 'c9' })], hooks, 800)
    expect(ids(out.list)).toEqual([1, 9])
  })
})

describe('mergeServerMessages 性能对照（旧实现 vs 新实现）', () => {
  const LIST_SIZE = 800
  const BATCH = 20
  const ROUNDS = 300

  const buildList = () => Array.from({ length: LIST_SIZE }, (_, i) => msg(i + 1))
  const buildIncoming = () => Array.from({ length: BATCH }, (_, i) => msg(LIST_SIZE + 1 + i))

  /** 旧实现的完整成本：重建 Set/Map + 全表 sort + 裁剪 + 整表重建索引（生产就是这么做的）。 */
  function legacyRound(list: readonly Message[], incoming: readonly Message[]): number {
    const merged = mergeLegacy(list, incoming, LIST_SIZE)
    const idx = new Map<number, Message>()
    const byClient = new Map<string, Message>()
    for (const m of merged) {
      idx.set(m.id, m)
      if (m.clientMsgId) byClient.set(m.clientMsgId, m)
    }
    return idx.size + byClient.size
  }

  /** 新实现的完整成本：一遍归并 + 只为增量项更新索引（store 里的真实做法）。 */
  function newRound(list: readonly Message[], incoming: readonly Message[], hooks: MergeHooks): number {
    const outcome = mergeServerMessages(list, incoming, hooks, LIST_SIZE)
    let inserted = 0
    for (const r of outcome.resolved) {
      if (!r.existing) inserted += 1
    }
    return inserted
  }

  const time = (fn: () => void): number => {
    const start = performance.now()
    for (let i = 0; i < ROUNDS; i++) fn()
    return performance.now() - start
  }

  it('800 条已加载 + 每批 20 条新消息：输出一致，吞吐见日志', () => {
    const legacyList = buildList()
    const incoming = buildIncoming()
    const legacyMs = time(() => void legacyRound(legacyList, incoming))

    const newList = buildList()
    const hooks = hooksFor(newList)
    const newMs = time(() => void newRound(newList, incoming, hooks))

    const legacyPerOp = legacyMs / ROUNDS
    const newPerOp = newMs / ROUNDS
    console.log(
      `[merge] ${LIST_SIZE} 条 + ${BATCH} 条新消息（含索引维护）：旧 ${legacyPerOp.toFixed(3)}ms/次，` +
        `新 ${newPerOp.toFixed(3)}ms/次，加速 ${(legacyPerOp / newPerOp).toFixed(2)}x`,
    )

    const legacyOut = mergeLegacy(buildList(), incoming, LIST_SIZE)
    const newOut = mergeServerMessages(buildList(), incoming, hooksFor(buildList()), LIST_SIZE)
    expect(ids(newOut.list)).toEqual(ids(legacyOut))
  })

  it('确认本地待发消息（每发一条都走一次）：不看全表', () => {
    const pending = { ...msg(-99, { clientMsgId: 'c99' }), pending: true } as Message
    const list = [...buildList(), pending]
    const incoming = [msg(LIST_SIZE + 1, { clientMsgId: 'c99' })]
    const hooks = hooksFor(list)

    // 每次都把确认过的 pending 复原（id 回到负数），否则第二轮起就没有「确认」可言
    const legacyMs = time(() => {
      pending.id = -99
      void legacyRound(list, incoming)
    })
    const newMs = time(() => {
      pending.id = -99
      pending.pending = true
      void newRound(list, incoming, hooks)
    })
    console.log(
      `[merge] 800 条 + 1 条乐观确认：旧 ${(legacyMs / ROUNDS).toFixed(3)}ms/次，` +
        `新 ${(newMs / ROUNDS).toFixed(3)}ms/次，加速 ${(legacyMs / newMs).toFixed(2)}x`,
    )
  })
})
