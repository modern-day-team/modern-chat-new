import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import { ApiError, onUnauthorized } from '@/core/network/http'

import { authApi } from '@/api'
import type { LoginResult } from '@/types/proto'
import { getToken, keepalivePost, setToken } from '@/core/network/http'
import type { User } from '@/types/proto'

export const useAuthStore = defineStore('auth', () => {
  const token = ref(getToken())
  const user = ref<User | null>(null)

  /** 会话结束回调：WS 断开、插件宿主停止等副作用由使用方注册，避免 store 之间循环依赖 */
  const sessionEndHandlers = new Set<() => void>()

  function onSessionEnd(fn: () => void) {
    sessionEndHandlers.add(fn)
    return () => sessionEndHandlers.delete(fn)
  }

  const isLoggedIn = computed(() => !!token.value)
  const isAdmin = computed(() => user.value?.role === 'admin')

  function applyAuth(payload: { token: string; user: User }) {
    token.value = payload.token
    setToken(payload.token)
    user.value = payload.user
  }

  /**
   * 密码登录：未开两步验证直接完成登录；已开启则**不落登录态**，返回
   * 票据与方式（调用方切到两步验证表单，verifyTwofa 通过后再落登录态）。
   */
  async function login(username: string, password: string): Promise<LoginResult> {
    const result = await authApi.login({ username, password })
    if ('twofa' in result) return result
    applyAuth(result)
    return result
  }

  /** 两步验证第二因子校验通过：落登录态（TOTP / 邮箱码 / 恢复码都走这里） */
  async function verifyTwofa(ticket: string, code: string) {
    applyAuth(await authApi.twofaVerify(ticket, code))
  }

  async function register(
    username: string,
    password: string,
    nickname: string,
    inviteCode?: string,
    email?: string,
    emailCode?: string,
  ) {
    applyAuth(await authApi.register({ username, password, nickname, inviteCode, email, emailCode }))
  }

  /** 发送注册邮箱验证码；返回服务端给的冷却秒数（冷却期内重复调用也成功） */
  async function sendRegisterCode(email: string): Promise<number> {
    const r = await authApi.emailCode(email)
    return r.cooldownSeconds ?? 60
  }

  /** 换绑邮箱：向新邮箱发验证码 */
  async function sendEmailChangeCode(email: string): Promise<number> {
    const r = await authApi.emailChangeCode(email)
    return r.cooldownSeconds ?? 60
  }

  async function fetchMe() {
    const usedToken = token.value
    if (!usedToken) return
    try {
      user.value = await authApi.me()
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) {
        // 本次请求用的令牌可能已被别处的新登录替换（多标签页 / 网页与 PC 客户端并用）：
        // http 层会忽略旧令牌迟到的 401，这里也不能把新登录态清掉，改为采用最新令牌重试。
        const latest = getToken()
        if (latest && latest !== usedToken) {
          token.value = latest
          return fetchMe()
        }
        logout()
        return
      }
      // 超时、离线、502 等网络类错误保留 token：否则一次网络抖动就把用户踢下线
      // （表现为「刷新后掉登录 / 打开设置页突然显示未登录」）
      throw e
    }
  }

  async function updateMe(body: { nickname?: string; email?: string; avatar?: string; avatarThumb?: string }) {
    user.value = await authApi.updateMe(body)
  }

  function logout() {
    const endedToken = token.value || getToken()
    const stored = getToken()
    // mc_auth 是 HttpOnly cookie，JS 无法删除；请后端下发过期 Set-Cookie。
    // 不这样做的话，退出登录后同一浏览器在 cookie 有效期内仍能直接访问 /uploads。
    // keepalive 保证页面跳转 / 刷新过程中请求也能发出，失败不影响本地登出。
    // 用本次要退出的令牌调登出接口：多标签页里旧标签退出时，不会把别处新登录的会话撤销。
    keepalivePost('/auth/logout', endedToken)
    token.value = ''
    user.value = null
    // 只在本地存储仍是「本次要退出的令牌」或已为空时清理：多标签页 / 旧客户端退出时，
    // 别处刚登录写入的新令牌不能被一起删掉（否则新页面一刷新就掉登录）。
    if (!stored || stored === endedToken) setToken('')
    // 让 WS、插件宿主等订阅方随登录态一起收尾，避免「已登出但连接还在收消息」
    for (const fn of sessionEndHandlers) fn()
  }

  // 401 由 core/network/http 统一捕获：同步清掉内存态，否则 store 里仍是「已登录」
  onUnauthorized(() => {
    logout()
  })

  return {
    token,
    user,
    isLoggedIn,
    isAdmin,
    /** 旧站迁移自动登录等场景：直接用服务端返回的会话写入本地 */
    applyAuth,
    login,
    verifyTwofa,
    register,
    sendRegisterCode,
    sendEmailChangeCode,
    fetchMe,
    updateMe,
    logout,
    onSessionEnd,
  }
})
