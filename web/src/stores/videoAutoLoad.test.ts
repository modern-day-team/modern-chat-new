import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useVideoAutoLoadStore } from './videoAutoLoad'

describe('已确认的上传大小', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('只向发送者本人提供自己上传记录的大小', () => {
    const store = useVideoAutoLoadStore()
    store.recordOwn('mine-1', 12 * 1024 * 1024)
    expect(store.sizeFor({ senderId: 7, clientMsgId: 'mine-1' }, 7)).toBe(12 * 1024 * 1024)
    // 对方可复用同一个 clientMsgId，却不能命中本人的大小记录。
    expect(store.sizeFor({ senderId: 8, clientMsgId: 'mine-1' }, 7)).toBeUndefined()
    expect(store.sizeFor({ senderId: 7, clientMsgId: 'mine-1' }, undefined)).toBeUndefined()
  })

  it('不记录无效值，也不按服务器数字 id 混用键空间', () => {
    const store = useVideoAutoLoadStore()
    store.recordOwn('42', 4096)
    store.recordOwn('bad', Number.NaN)
    store.recordOwn('zero', 0)
    store.recordOwn('', 4096)
    expect(store.sizeFor({ senderId: 7, clientMsgId: '42' }, 7)).toBe(4096)
    expect(store.sizeFor({ senderId: 7, clientMsgId: 'bad' }, 7)).toBeUndefined()
    expect(store.sizeFor({ senderId: 7, clientMsgId: 'zero' }, 7)).toBeUndefined()
    expect(store.sizes.size).toBe(1)
  })
})
