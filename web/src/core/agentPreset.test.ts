import { describe, expect, it } from 'vitest'

import { readAgentPresetQuery } from './agentPreset'

describe('agent market deep link', () => {
  it('parses name and prompt', () => {
    expect(readAgentPresetQuery({ 'agent-name': ' 会议纪要助手 ', 'agent-prompt': '总结讨论' })).toEqual({
      name: '会议纪要助手',
      prompt: '总结讨论',
    })
  })

  it('rejects missing/empty/array name', () => {
    expect(readAgentPresetQuery({})).toBeNull()
    expect(readAgentPresetQuery({ 'agent-name': '   ' })).toBeNull()
    expect(readAgentPresetQuery({ 'agent-name': ['a', 'b'] })).toBeNull()
  })

  it('truncates to server limits and tolerates missing prompt', () => {
    const preset = readAgentPresetQuery({ 'agent-name': '名'.repeat(40), 'agent-prompt': 'p'.repeat(5000) })
    expect(preset?.name.length).toBe(30)
    expect(preset?.prompt.length).toBe(4000)
    expect(readAgentPresetQuery({ 'agent-name': 'A' })?.prompt).toBe('')
  })
})
