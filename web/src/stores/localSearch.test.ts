import { describe, expect, it } from 'vitest'

import { contentMatches, searchableMessage } from './localSearch'
import type { Message } from '@/types/proto'

function msg(content: string, extra: Partial<Message> = {}): Message {
  return { id: 1, conversationId: 1, content, msgType: 'text', createdAt: '', senderId: 7, ...extra } as Message
}

describe('contentMatches', () => {
  it('大小写不敏感，空关键词直接不匹配', () => {
    const m = msg('Hello Chat Record')
    expect(contentMatches(m, 'chat')).toBe(true)
    expect(contentMatches(m, 'CHAT')).toBe(false) // 关键词约定由调用方先小写
    expect(contentMatches(m, '')).toBe(false)
    expect(contentMatches(msg(''), 'x')).toBe(false)
  })

  it('正文被改写后缓存失效（编辑 / 解密回填都会换字符串引用）', () => {
    const m = msg('原文')
    expect(contentMatches(m, '原文')).toBe(true)
    m.content = '改后的正文'
    expect(contentMatches(m, '原文')).toBe(false)
    expect(contentMatches(m, '改后')).toBe(true)
  })

  it('同一对象反复匹配结果一致', () => {
    const m = msg('repeat me')
    for (let i = 0; i < 3; i++) expect(contentMatches(m, 'repeat')).toBe(true)
  })
})

describe('searchableMessage', () => {
  const base = msg('正常文本')
  it('排除未落库 / 撤回 / 待发 / 非文本 / 密文', () => {
    expect(searchableMessage(base)).toBe(true)
    expect(searchableMessage(msg('x', { id: -3 }))).toBe(false)
    expect(searchableMessage(msg('x', { isRecalled: true }))).toBe(false)
    expect(searchableMessage(msg('x', { pending: true }))).toBe(false)
    expect(searchableMessage(msg('x', { msgType: 'image' }))).toBe(false)
    expect(searchableMessage(msg('enc1.abc'))).toBe(false)
    expect(searchableMessage(msg('enc2.abc'))).toBe(false)
    expect(searchableMessage(msg(''))).toBe(false)
  })
})

describe('本地搜索扫描的性能对照（旧写法 vs 缓存写法）', () => {
  const TOTAL = 20000
  const KEYWORDS = ['c', 'ch', 'cha', 'chat', 'chatt'] // 模拟逐字输入

  const build = () =>
    Array.from({ length: TOTAL }, (_, i) =>
      msg(`Message ${i}: Hello Chat Record — 一段普通的中文聊天内容，用于撑出真实长度的正文。`, {
        id: i + 1,
      }),
    )

  /** 旧写法：每条消息、每个关键词都 content.toLowerCase()。 */
  function naive(list: readonly Message[]): number {
    let hits = 0
    for (const kw of KEYWORDS) {
      for (const m of list) {
        if (m.content.toLowerCase().includes(kw)) hits++
      }
    }
    return hits
  }

  function cached(list: readonly Message[]): number {
    let hits = 0
    for (const kw of KEYWORDS) {
      for (const m of list) {
        if (contentMatches(m, kw)) hits++
      }
    }
    return hits
  }

  it('逐字输入 5 次：结果一致，吞吐见日志', () => {
    const rounds = 20
    const list1 = build()
    const list2 = build()

    const t0 = performance.now()
    for (let i = 0; i < rounds; i++) naive(list1)
    const naiveMs = performance.now() - t0

    const t1 = performance.now()
    for (let i = 0; i < rounds; i++) cached(list2)
    const cachedMs = performance.now() - t1

    expect(naive(build())).toBe(cached(build()))
    console.log(
      `[search] ${TOTAL} 条消息 × 逐字 5 次：旧 ${(naiveMs / rounds).toFixed(2)}ms/次，` +
        `新 ${(cachedMs / rounds).toFixed(2)}ms/次，加速 ${(naiveMs / cachedMs).toFixed(2)}x`,
    )
    // 性能对照基准：全量 npm test 并行跑 48 个文件时受 CPU 抢占影响会超过默认 5s，显式放宽超时
  }, 30_000)
})
