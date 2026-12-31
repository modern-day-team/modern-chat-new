import { expect, test, type Page } from '@playwright/test'

/**
 * 浏览器级冒烟：验证「应用能在真浏览器里启动」和「未登录的访问控制」。
 *
 * 这些是 Vitest + happy-dom 覆盖不到的失败面：模块加载顺序、样式入口、
 * 顶层 await、路由守卫里对 localStorage 的读取——任何一处炸掉都会白屏，
 * 而单测全部通过。
 *
 * 所有 /api 请求都打桩，所以不需要后端与数据库。
 */

const SITE_PAYLOAD = {
  name: 'ModernChat E2E',
  allowRegister: true,
  maintenanceMode: false,
  maintenanceMessage: '',
  requireInviteCode: false,
  requireEmail: false,
  requireEmailVerify: false,
  maxMessageLength: 5000,
  recallMinutes: 2,
  maxGroupMembers: 200,
  maxImageMB: 8,
  maxAudioMB: 8,
  maxFileMB: 200,
  maxVideoMB: 30,
  uploadRelayFallback: false,
  call: { enabled: false },
}

/**
 * 把 /api 全部打桩：默认 401（未登录），站点配置与版本探测给固定值。
 *
 * 注意 goto 一律用**不带前导斜杠**的相对路径（`login` 而不是 `/login`）：
 * baseURL 是 `http://host/app/`，`new URL('/login', base)` 会丢掉 `/app` 前缀
 * 落到站点根，页面直接 404——这是本套用例第一次跑时踩的坑。
 */
async function stubApi(page: Page): Promise<void> {
  // 用谓词而不是 glob：`**/api/**` 会把 vite 的开发模块路径（/app/src/.../api/...）
  // 也一起拦掉，浏览器拿到 JSON 当模块脚本执行，整页白屏。
  await page.route((url) => url.pathname.startsWith('/api/'), async (route) => {
    const url = route.request().url()
    if (url.includes('/api/site')) {
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(SITE_PAYLOAD) })
    }
    if (url.includes('/api/client/version')) {
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ minVersion: '0.0.0' }) })
    }
    // 其余一律「未登录」：/api/me 失败是登录页的正常状态。
    return route.fulfill({ status: 401, contentType: 'application/json', body: JSON.stringify({ error: '未登录' }) })
  })
  // WebSocket 不连（后端不存在）：直接关闭，避免用例期间反复重连退避。
  await page.routeWebSocket(
    (url) => url.pathname === '/ws',
    (ws) => ws.close(),
  )
}

/** 收集未捕获异常：这是「白屏级」问题的唯一可靠信号。 */
function collectPageErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (err) => errors.push(String(err?.message ?? err)))
  return errors
}

test('登录页可渲染且启动过程没有未捕获异常', async ({ page }) => {
  const errors = collectPageErrors(page)
  await stubApi(page)

  await page.goto('login')

  // 认证卡片渲染出来 = Vue 应用挂载成功、样式与 i18n 都加载完成。
  await expect(page.locator('.auth-card')).toBeVisible()
  // 账号 / 密码两个输入框 + 提交按钮
  await expect(page.locator('.auth-card input').first()).toBeVisible()
  await expect(page.locator('.auth-card button[type="submit"]').first()).toBeVisible()
  // 标题取站点名（来自 /api/site 打桩），证明站点配置链路也是通的
  await expect(page.locator('body')).toContainText('ModernChat E2E')
  // 品牌图必须真正解码成功：<img> 引 .ico 在 Chromium 会显示破图（naturalWidth=0）
  await expect
    .poll(async () => page.locator('.auth-card__mark').evaluate((img: HTMLImageElement) => img.naturalWidth))
    .toBeGreaterThan(0)

  expect(errors, `页面出现未捕获异常：\n${errors.join('\n')}`).toHaveLength(0)
})

test('认证页快捷设置 tooltip 不被视口裁切', async ({ page }) => {
  const errors = collectPageErrors(page)
  await stubApi(page)
  await page.goto('login')

  const trigger = page.locator('.quick-prefs button').first()
  await expect(trigger).toBeVisible()
  await trigger.hover()

  const tip = page.locator('.ui-tooltip')
  await expect(tip).toBeVisible()
  const box = await tip.boundingBox()
  const vp = page.viewportSize()
  expect(box).not.toBeNull()
  expect(vp).not.toBeNull()
  expect(box!.x).toBeGreaterThanOrEqual(0)
  expect(box!.y).toBeGreaterThanOrEqual(0)
  expect(box!.x + box!.width).toBeLessThanOrEqual(vp!.width)
  expect(box!.y + box!.height).toBeLessThanOrEqual(vp!.height)
  expect(errors).toHaveLength(0)
})

test('未登录访问受保护深链会被守卫重定向并保留 redirect', async ({ page }) => {
  const errors = collectPageErrors(page)
  await stubApi(page)

  // 用真正的受保护深链（群邀请落地页）：守卫只在目标不是 /chat 时才附加 redirect。
  // 注意 /chat/:id 并不存在，会被通配路由先重定向到 /chat，测不到 redirect。
  await page.goto('join/invite-token')

  await expect(page).toHaveURL(/\/login/)
  await expect(page.locator('.auth-card')).toBeVisible()
  expect(new URL(page.url()).searchParams.get('redirect')).toBe('/join/invite-token')

  expect(errors, `页面出现未捕获异常：\n${errors.join('\n')}`).toHaveLength(0)
})

test('深色主题不影响首屏渲染（不出现空白页）', async ({ page }) => {
  const errors = collectPageErrors(page)
  await stubApi(page)
  // 主题由 localStorage 预置（index.html 内联脚本读取），这里模拟「上次选了深色」
  await page.addInitScript(() => window.localStorage.setItem('mc_theme', 'dark'))

  await page.goto('login')

  await expect(page.locator('.auth-card')).toBeVisible()
  const mode = await page.evaluate(() => document.documentElement.getAttribute('theme-mode'))
  expect(mode).toBe('dark')
  expect(errors, `页面出现未捕获异常：\n${errors.join('\n')}`).toHaveLength(0)
})
