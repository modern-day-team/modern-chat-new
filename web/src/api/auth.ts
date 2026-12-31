import { http } from '@/core/network/http'
import { pathOf } from './paths'
import type { AuthPayload, LoginResult, TwofaEnableResult, TwofaStatus, User, UserSession } from '@/types/proto'

export const authApi = {
  register: (body: {
    username: string
    password: string
    nickname: string
    /** 站点开启「注册需邀请码」时必填 */
    inviteCode?: string
    /** 站点开启「注册需邮箱验证」时必填 */
    email?: string
    /** 邮件里的 6 位验证码 */
    emailCode?: string
  }) => http.post<AuthPayload>('/auth/register', body),
  login: (body: { username: string; password: string }) =>
    http.post<LoginResult>('/auth/login', body),
  /**
   * 旧站迁移自动登录：旧站带一次性 {token, key} 跳转过来，换本站 JWT。
   * token/key 一次性、有时效，失败即失效（前端提示用原密码登录）。
   */
  migrateLogin: (body: { token: string; key: string }) =>
    // 公开接口：旧票据换会话与当前登录态无关，不带 Authorization、401 也不跳登录页。
    // 开启 2FA 时返回 {twofa:true,ticket,method}，需再走 twofaVerify。
    http.post<LoginResult>('/auth/migrate-login', body, { skipAuth: true }),
  /** 统一登录是否启用（免鉴权）：登录页据此展示「统一登录」入口 */
  ssoStatus: () => http.get<{ enabled: boolean }>('/auth/sso/status'),
  /**
   * 统一登录：聚合登录中心回调页带一次性 ticket 跳过来，换本站 JWT。
   * 票据 5 分钟有效且只能用一次，失败即失效（回登录页重新发起）。
   */
  ssoExchange: (body: { ticket: string }) =>
    // 公开接口：票据本身就是凭据，不带 Authorization、401 也不跳登录页。
    // 开启 2FA 的账号会返回 {twofa:true,ticket,method}，需再走 twofaVerify。
    http.post<LoginResult>('/auth/sso/exchange', body, { skipAuth: true }),
  /**
   * 扫码登录：桌面端生成一次性会话（免鉴权），把返回 token 渲染成二维码。
   * 会话 5 分钟有效，过期需重新生成。
   */
  qrStart: () => http.post<{ token: string; expiresAt: string }>('/auth/qr/start', {}, { skipAuth: true }),
  /**
   * 扫码登录：桌面端轮询结果（免鉴权）。confirmed 时 token/user 一次性下发——
   * 首个成功轮询取走登录态，重试只会拿到 expired。
   */
  qrStatus: (token: string) =>
    http.post<
      | { status: 'pending' | 'expired' }
      | { status: 'confirmed'; twofa?: false; token: string; user: User }
      | { status: 'confirmed'; twofa: true; ticket: string; method: '' | 'app' | 'email' }
    >(
      '/auth/qr/status',
      { token },
      { skipAuth: true },
    ),
  /** 扫码登录：手机端（已登录）确认授权桌面登录；二维码无效/过期→400 */
  qrConfirm: (token: string) => http.post<{ ok: true }>('/auth/qr/confirm', { token }),

  /** 两步验证：登录第二因子校验（免鉴权，靠登录返回的票据；每票据最多试 5 次） */
  twofaVerify: (ticket: string, code: string) =>
    http.post<AuthPayload>('/auth/2fa/verify', { ticket, code }, { skipAuth: true }),
  /** 两步验证：登录期向本人邮箱发送验证码（免鉴权，靠票据；60s 冷却） */
  twofaEmailCodeForLogin: (ticket: string) =>
    http.post<{ ok: true; cooldownSeconds: number }>('/auth/2fa/email-code', { ticket }, { skipAuth: true }),

  /** 两步验证：本人状态（设置页） */
  twofaStatus: () => http.get<TwofaStatus>('/me/2fa'),
  /** 两步验证：生成 TOTP 密钥与 otpauth URL（前端本地渲染二维码） */
  twofaTotpSetup: () => http.post<{ secret: string; otpauthUrl: string }>('/me/2fa/totp/setup'),
  /** 两步验证：校验 6 位码后开启验证器应用方式，返回一次性恢复码 */
  twofaTotpEnable: (code: string, password: string) =>
    http.post<TwofaEnableResult>('/me/2fa/totp/enable', { code, password }),
  /** 两步验证：向本人邮箱发送开启用验证码（60s 冷却） */
  twofaEmailCode: () => http.post<{ ok: true; cooldownSeconds: number }>('/me/2fa/email/code'),
  /** 两步验证：校验邮箱验证码后开启邮箱方式，返回一次性恢复码 */
  twofaEmailEnable: (code: string, password: string) =>
    http.post<TwofaEnableResult>('/me/2fa/email/enable', { code, password }),
  /** 两步验证：关闭（需密码再认证，恢复码与密钥一并清除） */
  twofaDisable: (password: string) => http.post<{ ok: true }>('/me/2fa/disable', { password }),
  /** 发送注册验证码；返回剩余冷却秒数（冷却期内重复调用也返回 200） */
  emailCode: (email: string) =>
    http.post<{ ok: true; cooldownSeconds: number }>('/auth/email-code', { email }),
  forgot: (body: { email: string }) => http.post<{ ok: true }>('/auth/forgot', body),
  reset: (body: { token: string; newPassword: string }) =>
    http.post<{ ok: true }>('/auth/reset', { token: body.token, newPassword: body.newPassword }),
  me: () => http.get<User>('/me'),
  /** 退出所有设备：后端 token_version+1，所有旧 JWT 失效 */
  logoutOthers: () => http.post<{ ok: true }>('/me/logout-others'),
  /** 登录会话列表（设置页展示各端设备） */
  sessions: () => http.get<{ sessions: UserSession[] }>('/me/sessions'),
  /** 退出指定设备：该 token 立即失效并踢掉其 WS */
  revokeSession: (id: number) => http.delete<{ ok: true }>(pathOf('/me/sessions', [id])),
  updateMe: (body: {
    nickname?: string
    email?: string
    avatar?: string
    /** 同头像的 64×64 缩略图，列表接口只读它 */
    avatarThumb?: string
    /** 换绑邮箱时必填：发到新邮箱的验证码 */
    emailCode?: string
  }) => http.patch<User>('/me', body),
  /** 换绑邮箱：向新邮箱发验证码 */
  emailChangeCode: (email: string) =>
    http.post<{ ok: true; cooldownSeconds: number }>('/me/email-code', { email }),
}

// ===== 用户搜索 =====
