/**
 * 插件自定义消息类型的渲染管线（原 MessagePane 内联状态，抽成模块级单例：
 * MessagePane 与 MessageRow 两处都要读 renderedMap，消息 id 全局唯一，
 * 单例 Map 与每面板 Map 等价）。
 */
import { reactive } from 'vue'

import type { Message } from '@/types/proto'
import { whenPluginHost } from '@/composables/pluginHostLazy'
import type { UIDescNode } from '@/types/proto'

export interface RenderedDesc {
  nodes: UIDescNode[]
}

export const renderedMap = reactive<Record<number, RenderedDesc | 'failed' | undefined>>({})

/** 正在等待宿主/渲染的消息 id：防止宿主加载期间同一消息重复发起请求 */
const pending = new Set<number>()

export function ensureRendered(m: Message) {
  // chatcard 与 call（通话记录）是内核类型，不走插件渲染管线
  if (m.msgType === 'text' || m.msgType === 'chatcard' || m.msgType === 'call' || m.isRecalled) return
  if (renderedMap[m.id] !== undefined || pending.has(m.id)) return
  pending.add(m.id)
  void (async () => {
    try {
      // 宿主按需加载：没有启用插件时返回 null，按「无渲染器」处理；
      // 宿主仍在加载时这里等待，期间渲染占位，而不是把消息永久标成失败。
      const host = await whenPluginHost()
      if (renderedMap[m.id] !== undefined) return
      if (!host || !host.hasRenderer(m.msgType)) {
        renderedMap[m.id] = 'failed'
        return
      }
      let payload: unknown = m.content
      try {
        payload = JSON.parse(m.content)
      } catch {
        /* 非 JSON 原样传给插件 */
      }
      const panel = await host.requestRender(m.msgType, payload)
      renderedMap[m.id] = panel ? { nodes: panel.body } : 'failed'
    } catch {
      renderedMap[m.id] = 'failed'
    } finally {
      pending.delete(m.id)
    }
  })()
}

export function isRenderedOk(m: Message): boolean {
  const r = renderedMap[m.id]
  return !!r && r !== 'failed'
}

export function renderedNodes(m: Message): RenderedDesc['nodes'] {
  const r = renderedMap[m.id]
  return r && r !== 'failed' ? r.nodes : []
}