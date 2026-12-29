import { describe, expect, it } from 'vitest'

import { decodeAgentEnvelope, encodeAgentEnvelope } from './agentEnvelope'

describe('agent envelope', () => {
  it('round-trips agent text and metadata', () => {
    const raw = encodeAgentEnvelope({
      v: 1,
      kind: 'agent',
      agent: { id: 3, name: '小助手', color: '#0052D9' },
      text: '端侧回复',
    })
    const env = decodeAgentEnvelope(raw)
    expect(env?.text).toBe('端侧回复')
    expect(env?.agent.name).toBe('小助手')
    expect(env?.agent.id).toBe(3)
  })

  it('rejects ordinary text and malformed JSON', () => {
    expect(decodeAgentEnvelope('你好')).toBeNull()
    expect(decodeAgentEnvelope('{broken')).toBeNull()
    expect(decodeAgentEnvelope('{"v":1,"kind":"agent"}')).toBeNull()
    expect(decodeAgentEnvelope('{"v":1,"kind":"agent","text":"x","agent":{}}')).toBeNull()
  })

  it('normalizes missing id/color', () => {
    const env = decodeAgentEnvelope('{"v":1,"kind":"agent","text":"x","agent":{"name":"A"}}')
    expect(env?.agent.id).toBe(0)
    expect(env?.agent.color).toBe('#0052D9')
  })
})
