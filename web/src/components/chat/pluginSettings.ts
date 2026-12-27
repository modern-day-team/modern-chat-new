/**
 * 插件抽屉里「功能设置」的展示逻辑（纯函数）。
 *
 * 权限名合法集合以服务端 `server/internal/plugin/manifest.go` 的 ValidPermissions 为准，
 * 这里只负责「怎么讲清楚」：分组、风险标注、搜索筛选、反向依赖。判定（能否启用 /
 * 能否卸载）仍由服务端把关，前端不新增任何能力。
 *
 * 与 `pluginDeps.ts` 同一定位：纯数据 + 纯函数，可单测，组件只做渲染。
 */
import type { Plugin } from '@/types/proto'

import { splitDependency, unmetDeps } from './pluginDeps'

/** 权限分组：读取数据 / 发送与写入 / 界面 / 网络与存储 / 其它（未知权限兜底）。 */
export type PermGroup = 'read' | 'write' | 'ui' | 'net' | 'other'

/** 分组展示顺序：先讲「能读什么」，再讲「能做什么」，最后才是外发能力。 */
export const PERM_GROUP_ORDER: readonly PermGroup[] = ['read', 'write', 'ui', 'net', 'other']

const GROUP_OF: Readonly<Record<string, PermGroup>> = {
  'message:read': 'read',
  'conv:read': 'read',
  'message:send': 'write',
  'message:render': 'write',
  'conv:write': 'write',
  'file:upload': 'write',
  data: 'write',
  'ui:panel': 'ui',
  'ui:actions': 'ui',
  'ui:page': 'ui',
  'ui:host': 'ui',
  'ui:theme': 'ui',
  net: 'net',
  storage: 'net',
  ai: 'net',
}

/**
 * 高风险权限：能以你的身份说话、改动会话/群数据，或把内容发到站外。
 * 只用于视觉标注与安装弹窗里的提醒，不参与任何放行判断。
 */
export const HIGH_RISK_PERMS: ReadonlySet<string> = new Set([
  'message:send',
  'conv:write',
  'ui:host',
  'file:upload',
  'net',
  'ai',
])

/** 未知权限归入 other（服务端拒绝未知权限，这里只是别让旧数据渲染成空白）。 */
export function permGroupOf(perm: string): PermGroup {
  return GROUP_OF[perm] ?? 'other'
}

export function isHighRiskPerm(perm: string): boolean {
  return HIGH_RISK_PERMS.has(perm)
}

/**
 * 按分组归类，保持组内声明顺序（manifest 里的顺序 = 作者写的顺序，便于对照文档）。
 * 空分组不返回，调用方不必再过滤。
 */
export function groupPermissions(
  perms: readonly string[],
): Array<{ group: PermGroup; perms: string[] }> {
  const buckets = new Map<PermGroup, string[]>()
  for (const perm of perms) {
    const group = permGroupOf(perm)
    const list = buckets.get(group)
    if (list) list.push(perm)
    else buckets.set(group, [perm])
  }
  return PERM_GROUP_ORDER.flatMap((group) => {
    const perms2 = buckets.get(group)
    return perms2 ? [{ group, perms: perms2 }] : []
  })
}

/**
 * 权限说明文本（多行），例如：
 *
 * ```
 * 读取数据：读取新消息
 * 发送与写入：发送消息 ⚠ 可代你发言
 * ```
 *
 * 标签与分组文案由调用方注入（i18n 不在纯函数里解析），高风险条目追加后缀。
 */
export function describePermissions(
  perms: readonly string[],
  labelOf: (perm: string) => string,
  groupLabelOf: (group: PermGroup) => string,
  riskSuffix = '',
): string {
  return groupPermissions(perms)
    .map(({ group, perms: list }) => {
      const labels = list.map((perm) => labelOf(perm) + (isHighRiskPerm(perm) ? riskSuffix : ''))
      return `${groupLabelOf(group)}：${labels.join('、')}`
    })
    .join('\n')
}

/** 抽屉顶部的状态筛选。 */
export type PluginFilter = 'all' | 'enabled' | 'disabled' | 'attention'

/**
 * 插件是否真的在跑。`globalDisabled`（站长下架）优先级高于用户自己的 `enabled`：
 * 开关显示为关，统计与筛选必须一致，否则「已启用 3 个」会把下架的也算进去。
 */
export function isRunning(plugin: Pick<Plugin, 'enabled' | 'globalDisabled'>): boolean {
  return plugin.enabled && !plugin.globalDisabled
}

/** 「需处理」：被站长下架，或停用且依赖未就绪——这两种状态用户点开关也白点。 */
export function needsAttention(plugin: Plugin, installed: readonly Plugin[]): boolean {
  if (plugin.globalDisabled) return true
  return !plugin.enabled && unmetDeps(plugin, installed).length > 0
}

/**
 * 搜索 + 筛选。搜索覆盖名称、描述、版本、权限名、域名白名单与依赖，
 * 用户常记得的是「那个能联网的插件」而不是名字。
 *
 * @param installed 全量清单，用于判定依赖是否就绪（可传未过滤的列表）
 */
export function filterPlugins(
  plugins: readonly Plugin[],
  installed: readonly Plugin[],
  query: string,
  filter: PluginFilter,
): Plugin[] {
  const q = query.trim().toLowerCase()
  return plugins.filter((plugin) => {
    if (filter === 'enabled' && !isRunning(plugin)) return false
    if (filter === 'disabled' && isRunning(plugin)) return false
    if (filter === 'attention' && !needsAttention(plugin, installed)) return false
    if (!q) return true
    const haystack = [
      plugin.name,
      plugin.description,
      plugin.version,
      ...(plugin.permissions ?? []),
      ...(plugin.allowedHosts ?? []),
      ...(plugin.dependencies ?? []),
    ]
    return haystack.some((value) => value.toLowerCase().includes(q))
  })
}

/** 各筛选档位的数量，供分段控件直接显示「已启用 2」。 */
export function filterCounts(
  plugins: readonly Plugin[],
  installed: readonly Plugin[],
): Record<PluginFilter, number> {
  return {
    all: plugins.length,
    enabled: plugins.filter(isRunning).length,
    disabled: plugins.filter((p) => !isRunning(p)).length,
    attention: plugins.filter((p) => needsAttention(p, installed)).length,
  }
}

/** 某个插件被哪些插件依赖（反向依赖）：卸载前的破坏面提示。 */
export interface DependentRef {
  plugin: Plugin
  /** 依赖方声明的版本约束，例如 `^1.0.0` */
  requirement: string
  /** 依赖方是否正在运行——只有运行中的才会真的坏掉 */
  running: boolean
}

/**
 * 列出依赖 `name` 的其它插件。卸载前用它提示「先停用/卸载谁」，
 * 避免用户卸掉地基后在下一个插件启动时撞上运行时错误。
 */
export function dependentsOf(name: string, installed: readonly Plugin[]): DependentRef[] {
  const out: DependentRef[] = []
  for (const plugin of installed) {
    if (plugin.name === name) continue
    for (const raw of plugin.dependencies ?? []) {
      const dep = splitDependency(raw)
      if (dep.name !== name) continue
      out.push({ plugin, requirement: dep.requirement, running: isRunning(plugin) })
    }
  }
  return out
}

/** 按名称找插件（依赖标签点击定位用）。 */
export function findPluginByName(
  name: string,
  installed: readonly Plugin[],
): Plugin | undefined {
  return installed.find((plugin) => plugin.name === name)
}