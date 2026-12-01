import { describe, expect, it } from 'vitest'

import type { Message } from '@/types/proto'
import { canRecallMessage } from './messageRules'

function msg(over: Partial<Message> = {}): Message {
  return {
    id: 10,
    conversationId: 1,
    senderId: 7,
    clientMsgId: '',
    msgType: 'text',
    content: 'hi',
    isRecalled: false,
    createdAt: '2026-01-01T00:00:00.000Z',
    ...over,
  }
}

const NOW = new Date('2026-01-01T00:01:00.000Z').getTime()

describe('canRecallMessage', () => {
  it('自己的、时限内的消息可以撤回', () => {
    expect(canRecallMessage(msg(), 7, 2, NOW)).toBe(true)
  })

  it('别人的 / 已撤回 / 未落库的消息不能撤回', () => {
    expect(canRecallMessage(msg(), 8, 2, NOW)).toBe(false)
    expect(canRecallMessage(msg({ isRecalled: true }), 7, 2, NOW)).toBe(false)
    expect(canRecallMessage(msg({ id: -1 }), 7, 2, NOW)).toBe(false)
  })

  it('recallMinutes=0 表示后台关闭撤回', () => {
    expect(canRecallMessage(msg(), 7, 0, NOW)).toBe(false)
  })

  it('超过时限不能撤回（边界取严格小于）', () => {
    const atLimit = new Date('2026-01-01T00:02:00.000Z').getTime()
    expect(canRecallMessage(msg(), 7, 2, atLimit - 1)).toBe(true)
    expect(canRecallMessage(msg(), 7, 2, atLimit)).toBe(false)
  })
})