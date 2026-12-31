import { describe, expect, it } from 'vitest'

import type { Message } from '@/types/proto'
import { DisplayItemBuilder } from './displayItems'
import { RECALL_NOTICE_TTL } from '@/lib/messageRules'

function message(id: number, createdAt: string, extra: Partial<Message> = {}): Message {
  return {
    id,
    conversationId: 1,
    senderId: 2,
    msgType: 'text',
    content: `msg-${id}`,
    isRecalled: false,
    clientMsgId: `client-${id}`,
    createdAt,
    ...extra,
  } as Message
}

describe('DisplayItemBuilder', () => {
  it('复用来消息 item 引用，只替换真正变化的消息', () => {
    const builder = new DisplayItemBuilder()
    const firstMessage = message(1, '2026-12-16T08:00:00Z')
    const secondMessage = message(2, '2026-12-16T08:01:00Z')
    const first = builder.build([firstMessage, secondMessage], Date.now(), '今天', '昨天')
    const firstById = new Map(
      first.filter((item) => item.kind === 'msg').map((item) => [item.msg!.id, item]),
    )

    const thirdMessage = message(3, '2026-12-16T08:02:00Z')
    const second = builder.build(
      [firstMessage, secondMessage, thirdMessage],
      Date.now(),
      '今天',
      '昨天',
    )
    const secondById = new Map(
      second.filter((item) => item.kind === 'msg').map((item) => [item.msg!.id, item]),
    )

    expect(secondById.get(1)).toBe(firstById.get(1))
    expect(secondById.get(2)).toBe(firstById.get(2))
    expect(secondById.get(2)!.msg).toBe(secondMessage)
  })

  it('撤回提示到期后从结果移除', () => {
    const builder = new DisplayItemBuilder()
    const recalledAt = new Date(Date.now() - RECALL_NOTICE_TTL - 1000).toISOString()
    const expired = message(1, recalledAt, { isRecalled: true, recalledAt })
    const normal = message(2, new Date().toISOString())

    const items = builder.build([expired, normal], Date.now(), '今天', '昨天')
    const ids = items.filter((item) => item.kind === 'msg').map((item) => item.msg!.id)
    expect(ids).toEqual([2])
  })
})
