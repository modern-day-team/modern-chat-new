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
 *    期间显示占位而不是把消息永久标记为渲染失败。
 */
const instance = shallowRef<PluginHost | null>(null)
let startPromise: Promise<PluginHost | null> | null = null

/** 已加载的宿主实例（响应式；未加载时为 null），供菜单/状态读取 */
export const pluginHost = instance

/**
 * 启动宿主。默认只在「有启用插件」时加载模块；force=true 供插件管理抽屉使用——
 * 用户要安装/启停插件时必须拿到宿主运行时，即使当前没有启用插件。
 * 重复调用共享同一个 Promise；没有启用插件且未 force 时返回 null 并释放 Promise，
 * 之后打开插件抽屉仍可重新按需加载。
 */
export function startPluginHost(force = false): Promise<PluginHost | null> {
  if (startPromise) return startPromise
  startPromise = (async () => {
    const plugins = usePluginsStore()
    await plugins.loadActive()
    const hasActive = plugins.plugins.some((p) => !p.globalDisabled)
    if (!hasActive && !force) {
      startPromise = null
      return null
    }
    const { usePluginHost } = await import('./usePluginHost')
    const host = usePluginHost()
    instance.value = host
    // 清单刚拉过，start 内跳过重复请求
    await host.start(true)
    return host
  })().catch((e) => {
    console.warn('[plugin host] start failed:', e)
    startPromise = null
    return null
  })
  return startPromise
}

/**
 * 等待宿主可用。若尚未启动则主动启动（插件消息先于引导完成时也能渲染）；
 * 站点没有启用插件时返回 null，由调用方按「无渲染器」处理。
 */
export function whenPluginHost(): Promise<PluginHost | null> {
  return startPromise ?? startPluginHost()
}

/** 离开聊天页：停掉已加载宿主；若启动仍在途，等它完成后立即停止。 */
export function stopPluginHost() {
  const host = instance.value
  if (host) host.stop()
  else if (startPromise) void startPromise.then((h) => h?.stop())
  startPromise = null
}