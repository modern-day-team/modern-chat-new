import { describe, expect, it } from 'vitest'

import type { Conversation } from '@/types/proto'
import { insertConversationOrder, reorderConversationList, sortSidebarConversations } from './conversationOrder'

function conversation(
  id: number,
  lastMessageAt: string | null,
  extra: Partial<Conversation> = {},
): Conversation {
  return {
    id,
    type: 2,
    name: `conv-${id}`,
    lastMessageAt,
    unreadCount: 0,
    pinned: false,
    ...extra,
  } as Conversation
}

describe('conversationOrder', () => {
  it('置顶优先，其余按最后消息时间倒序，并排除系统会话', () => {
    const old = conversation(1, '2026-12-16T08:00:00Z')
    const recent = conversation(2, '2026-12-16T09:00:00Z')
    const pinned = conversation(3, '2026-12-15T09:00:00Z', { pinned: true })
    const system = conversation(4, '2026-12-16T10:00:00Z', { type: 3 })

    expect(
      sortSidebarConversations([old, recent, pinned, system]).map((c) => c.id),
    ).toEqual([3, 2, 1])
  })

  it('单条消息到达时只移动变化会话，未变化项保持同一引用', () => {
    const first = conversation(1, '2026-12-16T08:00:00Z')
    const second = conversation(2, '2026-12-16T09:00:00Z')
    const third = conversation(3, '2026-12-16T07:00:00Z')
    const ordered = sortSidebarConversations([first, second, third])

    first.lastMessageAt = '2026-12-16T10:00:00Z'
    insertConversationOrder(ordered, first)

    expect(ordered.map((c) => c.id)).toEqual([1, 2, 3])
    expect(ordered[1]).toBe(second)
    expect(ordered[2]).toBe(third)
  })

  it('同 id 的新对象会替换旧引用而不是产生重复项', () => {
    const first = conversation(1, '2026-12-16T08:00:00Z')
    const ordered = sortSidebarConversations([first])
    const replacement = conversation(1, '2026-12-16T08:00:00Z')

    insertConversationOrder(ordered, replacement)
    expect(ordered).toEqual([replacement])
  })

  it('同一时间的消息按 id 倒序稳定排序', () => {
    const at = '2026-12-16T08:00:00Z'
    const ordered = sortSidebarConversations([
      conversation(1, at),
      conversation(3, at),
      conversation(2, at),
    ])
    expect(ordered.map((c) => c.id)).toEqual([3, 2, 1])
  })
})

describe('reorderConversationList', () => {
  const build = () =>
    sortSidebarConversations([
      conversation(1, '2026-12-16T08:00:00Z'),
      conversation(2, '2026-12-16T09:00:00Z'),
      conversation(3, '2026-12-16T07:00:00Z'),
    ])

  it('顺序未变时返回 null（不产生新数组，侧栏不需要重新 diff）', () => {
    const ordered = build()
    // 顶部会话又收到一条更晚的消息：仍是第一，位置没变
    const top = ordered[0] as Conversation
    top.lastMessageAt = '2026-12-16T10:00:00Z'
    const next = reorderConversationList(ordered, top)
    expect(next).toBeNull()
    expect(ordered.map((c) => c.id)).toEqual([2, 1, 3])
  })

  it('连续 100 帧顺序都没变：100 次都不返回新数组', () => {
    const ordered = build()
    const top = ordered[0] as Conversation
    let changed = 0
    for (let i = 0; i < 100; i++) {
      top.lastMessageAt = `2026-12-16T10:00:${String(i).padStart(2, '0')}Z`
      if (reorderConversationList(ordered, top)) changed++
    }
    expect(changed).toBe(0)
  })

  it('真的越过了别的会话时返回新数组并排到正确位置', () => {
    const ordered = build()
    const last = ordered[2] as Conversation // id=3，最旧
    last.lastMessageAt = '2026-12-16T11:00:00Z'
    const next = reorderConversationList(ordered, last)
    expect(next).not.toBeNull()
    expect(next?.map((c) => c.id)).toEqual([3, 2, 1])
    // 未变化的会话引用保持稳定，行组件可跳过更新
    expect(next?.[1]).toBe(ordered[0])
  })

  it('列表里没有该会话时插入；系统会话不进侧栏', () => {
    const ordered = build()
    const fresh = conversation(9, '2026-12-16T12:00:00Z')
    expect(reorderConversationList(ordered, fresh)?.map((c) => c.id)).toEqual([9, 2, 1, 3])

    const system = conversation(10, '2026-12-16T12:00:00Z', { type: 3 })
    expect(reorderConversationList(ordered, system)).toBeNull()
  })
})

describe('reorderConversationList 成本对照（顶部会话持续收到消息）', () => {
  const build = (size: number) =>
    sortSidebarConversations(
      Array.from({ length: size }, (_, i) =>
        conversation(i + 1, new Date(Date.UTC(2026, 11, 16, 0, 0, size - i)).toISOString()),
      ),
    )

  const time = (fn: () => void, rounds: number): number => {
    const start = performance.now()
    for (let i = 0; i < rounds; i++) fn()
    return performance.now() - start
  }

  it('500 个会话、顺序不变的 1000 帧：旧写法每次复制整表，新写法只比邻居', () => {
    const rounds = 1000
    const ordered = build(500)
    const top = ordered[0] as Conversation

    const oldMs = time(() => {
      const next = ordered.slice()
      insertConversationOrder(next, top)
      void next.length
    }, rounds)

    const newMs = time(() => {
      void reorderConversationList(ordered, top)
    }, rounds)

    console.log(
      `[reorder] 500 会话 × ${rounds} 帧：旧 ${(oldMs / rounds).toFixed(4)}ms/帧，` +
        `新 ${(newMs / rounds).toFixed(4)}ms/帧，加速 ${(oldMs / newMs).toFixed(1)}x`,
    )
    expect(ordered).toHaveLength(500)
  })
})
