import { describe, expect, it } from 'vitest'

import type { Conversation } from '@/types/proto'
import { insertConversationOrder, sortSidebarConversations } from './conversationOrder'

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
