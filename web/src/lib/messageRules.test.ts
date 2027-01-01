import { describe, expect, it } from 'vitest'

import type { Message } from '@/types/proto'
import {
  callRecordCounterpartId,
  canRecallMessage,
  detectMentionIds,
  formatCallDuration,
  isMediaMsgType,
  isOutgoingCallRecord,
  parseCallRecord,
  quotePreviewText,
  recallNoticeDeadline,
  recallNoticeVisible,
  RECALL_NOTICE_TTL,
} from './messageRules'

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

describe('detectMentionIds', () => {
  it('识别 @昵称 并忽略不匹配的成员', () => {
    const members = [
      { id: 1, nickname: '张三' },
      { id: 2, nickname: 'Alice' },
      { id: 3, nickname: '' },
    ]
    expect(detectMentionIds('你好 @张三 请看', members)).toEqual([1])
    expect(detectMentionIds('hi @Alice and @Bob', members)).toEqual([2])
    expect(detectMentionIds('没有提及', members)).toEqual([])
    expect(detectMentionIds('@张三丰 不是张三', members)).toEqual([])
    expect(detectMentionIds('@AliceSmith hi', members)).toEqual([])
  })
})

describe('isMediaMsgType', () => {
  it('媒体/文件类型返回 true，文本与卡片返回 false', () => {
    for (const t of ['image', 'audio', 'sticker', 'video', 'file'])
      expect(isMediaMsgType(t)).toBe(true)
    for (const t of ['text', 'chatcard', 'recalled']) expect(isMediaMsgType(t)).toBe(false)
  })
})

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

describe('recallNoticeVisible', () => {
  const recalledAt = '2026-01-01T00:00:00.000Z'
  const base = new Date(recalledAt).getTime()

  it('未撤回的消息始终可见', () => {
    expect(recallNoticeVisible(msg(), NOW)).toBe(true)
  })

  it('撤回提示 3 分钟内可见，到点移除', () => {
    const m = msg({ isRecalled: true, recalledAt })
    expect(recallNoticeVisible(m, base + RECALL_NOTICE_TTL - 1)).toBe(true)
    expect(recallNoticeVisible(m, base + RECALL_NOTICE_TTL)).toBe(false)
  })

  it('无 recalledAt 的历史数据按已过期处理', () => {
    expect(recallNoticeVisible(msg({ isRecalled: true }), NOW)).toBe(false)
  })
})

describe('recallNoticeDeadline', () => {
  it('给出撤回提示的到期时刻，供精确调度定时器', () => {
    const recalledAt = '2026-01-01T00:00:00.000Z'
    expect(recallNoticeDeadline(msg({ isRecalled: true, recalledAt }))).toBe(
      new Date(recalledAt).getTime() + RECALL_NOTICE_TTL,
    )
    expect(recallNoticeDeadline(msg())).toBe(0)
  })
})

describe('通话记录消息', () => {
  it('解析合法的 content JSON（发起方写 callerName 而不是 callerId）', () => {
    const rec = parseCallRecord('{"peerId":2,"mediaType":"video","seconds":24,"callerName":"张三"}')
    expect(rec).toEqual({ peerId: 2, mediaType: 'video', seconds: 24, callerName: '张三' })
  })

  it('旧记录（只有 callerId 没有 callerName）仍能解析，callerName 为空串', () => {
    const rec = parseCallRecord('{"peerId":7,"mediaType":"audio","seconds":93,"callerId":3}')
    expect(rec).toEqual({ peerId: 7, mediaType: 'audio', seconds: 93, callerName: '' })
  })

  it('缺字段 / 非法值 / 非 JSON 返回 null（回退通用渲染）', () => {
    expect(parseCallRecord('')).toBe(null)
    expect(parseCallRecord(null)).toBe(null)
    expect(parseCallRecord('not-json')).toBe(null)
    expect(parseCallRecord('{"peerId":0,"seconds":1,"callerName":"张三"}')).toBe(null)
    expect(parseCallRecord('{"peerId":7,"seconds":-1,"callerName":"张三"}')).toBe(null)
    expect(parseCallRecord('{"peerId":7,"seconds":1}')).not.toBe(null)
  })

  it('mediaType 未知值归一为 audio；seconds 向下取整', () => {
    const rec = parseCallRecord('{"peerId":7,"mediaType":"weird","seconds":12.9,"callerName":"张三"}')
    expect(rec?.mediaType).toBe('audio')
    expect(rec?.seconds).toBe(12)
  })

  it('呼入记录要展示的对方是发起方（senderId），绝不回落成 peerId（那是自己）', () => {
    const legacy = parseCallRecord('{"peerId":2,"mediaType":"video","seconds":24,"callerId":3}')!
    // 呼入：当前用户是 peerId=2，发起方是 senderId=3
    expect(callRecordCounterpartId(legacy, 3, false)).toBe(3)
    expect(callRecordCounterpartId(legacy, 3, false)).not.toBe(2)
    // senderId 缺失（脏数据）时返回 null 由调用方走占位文案，而不是误显示自己
    expect(callRecordCounterpartId(legacy, undefined, false)).toBe(null)
    expect(callRecordCounterpartId(legacy, 0, false)).toBe(null)
    // 呼出：对方就是记录里的 peerId
    expect(callRecordCounterpartId(legacy, 2, true)).toBe(2)
  })

  it('时长格式化：mm:ss，超过 1 小时用 h:mm:ss', () => {
    expect(formatCallDuration(0)).toBe('00:00')
    expect(formatCallDuration(93)).toBe('01:33')
    expect(formatCallDuration(3725)).toBe('1:02:05')
    expect(formatCallDuration(-5)).toBe('00:00')
  })

  it('只有发起方一侧算「我发起的」（以消息 senderId 判定，不再依赖记录内容里的 id）', () => {
    expect(isOutgoingCallRecord(3, 3)).toBe(true)
    expect(isOutgoingCallRecord(3, 7)).toBe(false)
    expect(isOutgoingCallRecord(3, undefined)).toBe(false)
    expect(isOutgoingCallRecord(undefined, 3)).toBe(false)
  })
})

describe('quotePreviewText 引用摘要文本', () => {
  it('60 字以内原样返回，超长截断并加省略号（与服务端 AttachReply 一致）', () => {
    expect(quotePreviewText('先用来测试视频连通性')).toBe('先用来测试视频连通性')
    const sixty = '字'.repeat(60)
    expect(quotePreviewText(sixty)).toBe(sixty)
    const long = '字'.repeat(61)
    expect(quotePreviewText(long)).toBe(`${'字'.repeat(60)}…`)
  })

  it('按字符（rune）计数而不是 UTF-16 码元，emoji 不会被截半', () => {
    const emojis = '😀'.repeat(61)
    const out = quotePreviewText(emojis)
    expect(out).toBe(`${'😀'.repeat(60)}…`)
    expect(out.includes('\uFFFD')).toBe(false)
  })
})
