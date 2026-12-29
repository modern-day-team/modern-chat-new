import { reactive, ref } from 'vue'
import { defineStore } from 'pinia'

import { agentApi, type AgentCreateInput, type AgentUpdateInput } from '@/core/network/endpoints'
import type { AgentPreset } from '@/optional/agent/preset'
import type { Agent, AgentAudit, AgentBrief } from '@/types/proto'

/**
 * Agent 身份、会话绑定与审计。流式 run 的状态由 conversations store 持有，
 * 这里只负责 REST 与「当前会话可见的 Agent 摘要」缓存，避免与消息域循环依赖。
 */
export const useAgentsStore = defineStore('agents', () => {
  const mine = ref<Agent[]>([])
  const mineLoaded = ref(false)
  const mineLoading = ref(false)

  const convAgents = reactive<Record<number, AgentBrief[]>>({})
  const convLoading = reactive<Record<number, boolean>>({})
  const auditRows = reactive<Record<number, AgentAudit[]>>({})
  // 市场深链：管理弹窗打开状态与预填内容。由 ChatLayout 解析 query 后设置，
  // MessageComposer 的弹窗读取；不自动创建，用户点「创建」才算确认。
  const managerOpen = ref(false)
  const managerPreset = ref<AgentPreset | null>(null)

  async function loadMine(force = false): Promise<Agent[]> {
    if (mineLoaded.value && !force) return mine.value
    if (mineLoading.value) return mine.value
    mineLoading.value = true
    try {
      const rows = await agentApi.list()
      mine.value = Array.isArray(rows) ? rows : []
      mineLoaded.value = true
      return mine.value
    } finally {
      mineLoading.value = false
    }
  }

  async function loadConvAgents(convId: number, force = false): Promise<AgentBrief[]> {
    if (!convId) return []
    if (convAgents[convId] && !force) return convAgents[convId]
    if (convLoading[convId]) return convAgents[convId] ?? []
    convLoading[convId] = true
    try {
      const rows = await agentApi.convAgents(convId)
      convAgents[convId] = Array.isArray(rows) ? rows : []
      return convAgents[convId]
    } catch {
      // 接口异常时保持旧缓存，不把整栏打空；调用方按需重试
      return convAgents[convId] ?? []
    } finally {
      convLoading[convId] = false
    }
  }

  function briefOf(convId: number, agentId: number): AgentBrief | undefined {
    return (
      convAgents[convId]?.find((a) => a.id === agentId) ??
      mine.value.find((a) => a.id === agentId)
    )
  }

  async function create(input: AgentCreateInput): Promise<Agent> {
    const row = await agentApi.create(input)
    mine.value = [row, ...mine.value.filter((a) => a.id !== row.id)]
    mineLoaded.value = true
    return row
  }

  async function update(id: number, input: AgentUpdateInput): Promise<Agent> {
    const row = await agentApi.update(id, input)
    mine.value = mine.value.map((a) => (a.id === id ? row : a))
    for (const convId of Object.keys(convAgents)) {
      const list = convAgents[Number(convId)]
      if (!list) continue
      convAgents[Number(convId)] = list.map((a) => (a.id === id ? { ...a, ...row } : a))
    }
    return row
  }

  async function remove(id: number): Promise<void> {
    await agentApi.remove(id)
    mine.value = mine.value.filter((a) => a.id !== id)
    delete auditRows[id]
    for (const convId of Object.keys(convAgents)) {
      const list = convAgents[Number(convId)]
      if (!list) continue
      convAgents[Number(convId)] = list.filter((a) => a.id !== id)
    }
  }

  async function bind(convId: number, agentId: number): Promise<void> {
    await agentApi.bind(convId, agentId)
    await loadConvAgents(convId, true)
  }

  async function unbind(convId: number, agentId: number): Promise<void> {
    await agentApi.unbind(convId, agentId)
    await loadConvAgents(convId, true)
  }

  async function loadAudits(agentId: number): Promise<AgentAudit[]> {
    const res = await agentApi.audits(agentId)
    auditRows[agentId] = Array.isArray(res.audits) ? res.audits : []
    return auditRows[agentId]
  }

  function openManager(preset: AgentPreset | null = null) {
    managerPreset.value = preset
    managerOpen.value = true
  }

  function closeManager() {
    managerOpen.value = false
  }

  function reset() {
    managerOpen.value = false
    managerPreset.value = null
    mine.value = []
    mineLoaded.value = false
    for (const k of Object.keys(convAgents)) delete convAgents[Number(k)]
    for (const k of Object.keys(convLoading)) delete convLoading[Number(k)]
    for (const k of Object.keys(auditRows)) delete auditRows[Number(k)]
  }

  return {
    mine,
    mineLoaded,
    mineLoading,
    convAgents,
    convLoading,
    auditRows,
    managerOpen,
    managerPreset,
    openManager,
    closeManager,
    loadMine,
    loadConvAgents,
    briefOf,
    create,
    update,
    remove,
    bind,
    unbind,
    loadAudits,
    reset,
  }
})