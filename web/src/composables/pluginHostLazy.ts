import { shallowRef } from 'vue'

import type { PluginHost } from './usePluginHost'
import { usePluginsStore } from '@/stores/plugins'

/**
 * 插件宿主的懒加载入口。
 *
 * 宿主模块（沙箱、SDK、运行时编排）约 34 KB 源码 / 11 KB gzip，而多数站点并没有
 * 启用插件。聊天首屏若静态 import 它，所有用户都要为一段可能永不执行的代码付费。
 * 这里改为：
 *  - 先只拉 active 清单（小接口）；没有启用插件时完全不下载宿主 chunk；
 *  - 有插件时才动态 import 宿主并启动；
 *  - 插件消息渲染（pluginRenders）通过 whenPluginHost() 等待宿主就绪，
 *    期间显示占位而不是把消息永久标记为渲染失败；
 *  - 「确认没有启用插件」短期记住，避免每次切会话/插件消息渲染都重复拉清单。
 */
const instance = shallowRef<PluginHost | null>(null)
let startPromise: Promise<PluginHost | null> | null = null
/** 无启用插件的负结果有效期：到期后允许重新检查（插件可能刚从别的端启用） */
const NO_PLUGINS_RETRY_MS = 30_000
let noPluginsUntil = 0

/** 已加载的宿主实例（响应式；未加载时为 null），供菜单/状态读取 */
export const pluginHost = instance

/**
 * 启动宿主。默认只在「有启用插件」时加载模块；force=true 供插件管理抽屉使用——
 * 用户要安装/启停插件时必须拿到宿主运行时，即使当前没有启用插件。
 * 未启用插件的负结果缓存 30 秒，期间 whenPluginHost() 不会重复请求 active 清单；
 * force 会跳过负缓存并重新检查。
 */
export function startPluginHost(force = false): Promise<PluginHost | null> {
  if (startPromise) return startPromise
  if (instance.value) return Promise.resolve(instance.value)
  if (!force && Date.now() < noPluginsUntil) return Promise.resolve(null)

  startPromise = (async () => {
    const plugins = usePluginsStore()
    await plugins.loadActive()
    const hasActive = plugins.plugins.some((p) => !p.globalDisabled)
    if (!hasActive && !force) {
      noPluginsUntil = Date.now() + NO_PLUGINS_RETRY_MS
      return null
    }
    noPluginsUntil = 0
    const { usePluginHost } = await import('./usePluginHost')
    const host = usePluginHost()
    instance.value = host
    // 清单刚拉过，start 内跳过重复请求
    await host.start(true)
    return host
  })()
    .catch((e) => {
      console.warn('[plugin host] start failed:', e)
      return null
    })
    .finally(() => {
      // 成功的宿主由 instance 复用；失败/无插件不保留 Promise，避免卡住后续重试。
      startPromise = null
    })
  return startPromise
}

/**
 * 等待宿主可用。已加载时直接复用；未加载则按需启动（插件消息先于引导完成也能渲染）。
 * 站点没有启用插件时返回 null，由调用方按「无渲染器」处理。
 */
export function whenPluginHost(): Promise<PluginHost | null> {
  if (instance.value) return Promise.resolve(instance.value)
  return startPromise ?? startPluginHost()
}

/** 离开聊天页：停掉已加载宿主；若启动仍在途，等它完成后立即停止。 */
export function stopPluginHost() {
  const host = instance.value
  if (host) {
    host.stop()
    instance.value = null
  } else if (startPromise) {
    void startPromise.then((h) => {
      h?.stop()
      if (instance.value === h) instance.value = null
    })
  }
  startPromise = null
  noPluginsUntil = 0
}