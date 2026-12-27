/**
 * Agent 市场深链解析（官网 → 聊天应用）：
 * /app/chat?agent-name=<名称>&agent-prompt=<系统提示词>
 * 只做解析与裁剪，不导航/不创建；是否落库由用户在 Agent 管理弹窗里确认。
 */
export interface AgentPreset {
  name: string
  prompt: string
}

export function readAgentPresetQuery(q: Record<string, unknown>): AgentPreset | null {
  const rawName = q['agent-name']
  if (typeof rawName !== 'string' || !rawName.trim()) return null
  const rawPrompt = q['agent-prompt']
  return {
    name: rawName.trim().slice(0, 30),
    prompt: typeof rawPrompt === 'string' ? rawPrompt.slice(0, 4000) : '',
  }
}
