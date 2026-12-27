/**
 * E2EE 端侧 Agent 信封：把 Agent 回复的展示信息放进加密前的明文 JSON，
 * 服务端只看到 enc1. 密文；接收端解密后据此渲染为 Agent 气泡。
 * 这是 P4 的端侧协议，不改变 WS/REST 字段与 enc1. 信封格式。
 */
export interface AgentEnvelopeAgent {
  id: number
  name: string
  color: string
}

export interface AgentEnvelope {
  v: 1
  kind: 'agent'
  agent: AgentEnvelopeAgent
  text: string
}

export function encodeAgentEnvelope(env: AgentEnvelope): string {
  return JSON.stringify(env)
}

export function decodeAgentEnvelope(plain: string): AgentEnvelope | null {
  if (!plain.startsWith('{')) return null
  try {
    const raw = JSON.parse(plain) as Partial<AgentEnvelope>
    if (raw?.v !== 1 || raw.kind !== 'agent' || typeof raw.text !== 'string') return null
    if (!raw.agent || typeof raw.agent.name !== 'string') return null
    return {
      v: 1,
      kind: 'agent',
      agent: {
        id: typeof raw.agent.id === 'number' ? raw.agent.id : 0,
        name: raw.agent.name,
        color: typeof raw.agent.color === 'string' ? raw.agent.color : '#0052D9',
      },
      text: raw.text,
    }
  } catch {
    return null
  }
}
