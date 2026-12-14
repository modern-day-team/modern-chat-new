// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { needsBackfill } from './conversations'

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
