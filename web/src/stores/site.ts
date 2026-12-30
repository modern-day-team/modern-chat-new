import { ref } from 'vue'
import { defineStore } from 'pinia'

import { siteApi, type SiteConfig } from '@/core/network/endpoints'
import { useE2EEStore } from './e2ee'

/**
 * 站点公开配置（GET /api/site，免登录）。
 *
 * 站长在后台改完站点名 / 消息长度 / 撤回时限 / 上传上限后，
 * 前端不需要改代码就能跟上——登录页、输入框、右键菜单都从这里取值。
 * 拉取失败时用默认值兜底：聊天功能不因一个配置接口挂掉而不可用。
 */
export const useSiteStore = defineStore('site', () => {
  // 默认值一律取「最保守」：配置没拉回来之前不露出注册入口、不渲染邮箱字段。
  // 用 fail-open 默认值会让用户在站点关闭注册 / 未配邮件服务时白填一遍表单。
  const config = ref<SiteConfig>({
    name: 'ModernChat',
    allowRegister: false,
    maintenanceMode: false,
    maintenanceMessage: '站点正在维护，请稍后再试。',
    requireInviteCode: false,
    requireEmail: false,
    requireEmailVerify: false,
    maxMessageLength: 1000,
    recallMinutes: 2,
    maxGroupMembers: 200,
    maxImageMB: 8,
    maxAudioMB: 5,
    maxFileMB: 20,
    maxVideoMB: 30,
    // 直传失败是否允许回退服务器中转；保守默认关闭（失败即报错，不静默中转）
    uploadRelayFallback: false,
    // 保守默认：站点配置未拉回前不显示通话入口，拉回后按站长设置纠正
    call: { enabled: false, configured: false },
    // 与后端默认一致：全局开启 E2EE；拉回配置后按站长开关纠正
    e2eeEnabled: true,
  })
  const loaded = ref(false)
  /** 上次成功响应的 ETag：轮询带上 If-None-Match，未变化时服务端回 304 */
  let etag = ''

  async function refresh() {
    try {
      const res = await siteApi.getWithEtag(etag)
      if (res.notModified) {
        // 配置没变：保留原对象引用，订阅了 config 的输入区 / 消息菜单不重算
        loaded.value = true
        return
      }
      etag = res.etag
      const next = res.config
      const prev = config.value
      // 值没变就不要整体替换 config：MessagePane 的 canRecall、输入区字数上限、
      // 上传体积提示等都订阅了 config，替换对象会让它们每 30 秒全部失效重算
      //（表现为整屏消息气泡重渲一次）。
      // call 是对象：服务端每次响应都会新建 `{"enabled":...}`，按引用比较会永远判「变了」，
      // 所以只比较其中稳定的标量字段（call.enabled），循环里跳过 call 本身。
      const changed =
        next.call.enabled !== prev.call.enabled ||
        next.call.configured !== prev.call.configured ||
        (Object.keys(next) as Array<keyof SiteConfig>).some(
          (k) => k !== 'call' && next[k] !== prev[k],
        )
      if (changed) config.value = next
      // 全局加密开关随时同步到 E2EE store，已打开会话不再继续发密文/明文
      useE2EEStore().setGlobalEnabled(next.e2eeEnabled !== false)
      loaded.value = true
      // 标题统一由 App.vue 维护（要叠加未读数，这里直接写会被 30 秒轮询覆盖）
    } catch {
      // 保持上一次的值：拉取失败不能误判成「维护结束」把用户放进去
    }
  }

  /** 首屏拉一次 */
  async function load() {
    if (loaded.value) return
    await refresh()
  }

  return { config, loaded, load, refresh }
})
