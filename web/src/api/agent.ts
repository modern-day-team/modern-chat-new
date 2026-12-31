import { http } from '@/core/network/http'
import type { AgentCreateInput, AgentUpdateInput, AgentWorkflowInput } from './types'
import type { Agent, AgentAudit, AgentBrief, AgentRun, AgentRunEvent, AgentWorkflow } from '@/types/proto'

/** Agent 路径集中拼接，避免调用处重复写模板串 */
const agentPath = (id: number) => `/agents/${id}`
const convAgentPath = (convId: number, agentId: number) =>
  `/conversations/${convId}/agents/${agentId}`

/** 定时任务路径集中拼接，避免调用处重复写模板串 */
const workflowPath = (id: number) => `/agent-workflows/${id}`

export const agentApi = {
  list: () => http.get<Agent[]>('/agents'),
  create: (body: AgentCreateInput) => http.post<Agent>('/agents', body),
  get: (id: number) => http.get<Agent>(agentPath(id)),
  update: (id: number, body: AgentUpdateInput) => http.patch<Agent>(agentPath(id), body),
  remove: (id: number) => http.delete<{ ok: true }>(agentPath(id)),
  audits: (id: number, limit = 50) =>
    http.get<{ audits: AgentAudit[] }>(`/agents/${id}/audits`, { limit }),
  verifyAudits: (id: number) =>
    http.get<{ ok: boolean; count: number; brokenAt?: number }>(`/agents/${id}/audits/verify`),
  convAgents: (convId: number) => http.get<AgentBrief[]>(`/conversations/${convId}/agents`),
  bind: (convId: number, agentId: number) =>
    http.post<{ ok: true }>(`/conversations/${convId}/agents`, { agentId }),
  unbind: (convId: number, agentId: number) => http.delete<{ ok: true }>(convAgentPath(convId, agentId)),
  runs: (convId: number, limit = 20) =>
    http.get<AgentRun[]>(`/conversations/${convId}/agent-runs`, { limit }),
  run: (convId: number, runId: number, afterSeq = 0) =>
    http.get<{ run: AgentRun; events: AgentRunEvent[] }>(
      `/conversations/${convId}/agent-runs/${runId}`,
      { afterSeq },
    ),
}

export const workflowApi = {
  list: (convId?: number) =>
    http.get<AgentWorkflow[]>('/agent-workflows', convId ? { convId } : undefined),
  create: (body: AgentWorkflowInput) => http.post<AgentWorkflow>('/agent-workflows', body),
  update: (id: number, body: { name?: string; prompt?: string; intervalMinutes?: number; enabled?: boolean }) =>
    http.patch<AgentWorkflow>(workflowPath(id), body),
  remove: (id: number) => http.delete<{ ok: true }>(workflowPath(id)),
}

// ===== 插件 =====
