// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import type { MessagesPage } from '@/core/network/endpoints'
import type { Message } from '@/types/proto'
import { collectBackfillMessages, needsBackfill } from './conversations'

/**
 * 回归：messages.id 是全局自增主键，同一会话的消息 id 常常不连续
 *（其他会话交错写入、删除的消息不下发）。旧实现用相邻 id 差值 > 2 推断
 * 「缓存缺口」，导致多会话交错时每次重连都误判、重复拉同一批消息。
 * 现在只信服务端的 unreadCount + lastReadMessageId，与 id 间隔彻底解耦。
 */

describe('needsBackfill 不依赖消息 id 间隔', () => {
  it('同一会话消息 id 跨度很大（跨会话交错写入）但无未读时不补拉', () => {
    // 模拟一个会话里已加载的消息 id：1、305、1024，中间是别的会话写进去的全局 id
    const conv = { unreadCount: 0, lastReadMessageId: 1024 }
    expect(needsBackfill(conv)).toBe(false)
  })

  it('未读为 0 时，即便已读游标很大也不补拉', () => {
    const conv = { unreadCount: 0, lastReadMessageId: 9999 }
    expect(needsBackfill(conv)).toBe(false)
  })

  it('未读 > 0 且游标有效才补拉', () => {
    expect(needsBackfill({ unreadCount: 3, lastReadMessageId: 305 })).toBe(true)
  })

  it('有未读但从未读过（游标 0）时不补拉', () => {
    expect(needsBackfill({ unreadCount: 5, lastReadMessageId: 0 })).toBe(false)
  })

  it('游标字段缺失时不补拉', () => {
    expect(needsBackfill({ unreadCount: 5 })).toBe(false)
  })

  it('无会话对象时不补拉', () => {
    expect(needsBackfill(undefined)).toBe(false)
  })
})

function message(id: number): Message {
  return {
    id,
    conversationId: 1,
    senderId: 2,
    clientMsgId: `client-${id}`,
    msgType: 'text',
    content: `msg-${id}`,
    isRecalled: false,
    createdAt: '2026-12-16T08:00:00Z',
  }
}

function page(ids: number[], hasMore = true): MessagesPage {
  return { messages: ids.map(message), hasMore }
}

describe('collectBackfillMessages', () => {
  it('串行取页但只返回一个待合并批次', async () => {
    const calls: number[] = []
    const result = await collectBackfillMessages(10, 12, async (after) => {
      calls.push(after)
      return after === 10 ? page([11], true) : page([12], true)
    })

    expect(calls).toEqual([10, 11])
    expect(result.messages.map((m) => m.id)).toEqual([11, 12])
    expect(result.afterId).toBe(12)
  })

  it('接上本地最新消息后停止翻页', async () => {
    let calls = 0
    const result = await collectBackfillMessages(100, 102, async () => {
      calls += 1
      return page([102], true)
    })

    expect(calls).toBe(1)
    expect(result.afterId).toBe(102)
  })

  it('游标不前进时停止，避免重复空拉', async () => {
    let calls = 0
    const result = await collectBackfillMessages(100, 0, async () => {
      calls += 1
      return page([100], true)
    })

    expect(calls).toBe(1)
    expect(result.messages.map((m) => m.id)).toEqual([100])
    expect(result.afterId).toBe(100)
  })
})
