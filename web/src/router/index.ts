import { createRouter, createWebHistory } from 'vue-router'

import { useAuthStore } from '@/stores/auth'

const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes: [
    { path: '/login', name: 'login', component: () => import('@/views/auth/AuthView.vue'), meta: { guest: true } },
    // 统一登录回跳页：聚合中心授权后 302 到这里（带一次性 ticket）。
    // 不加 guest：本机残留登录态不能挡掉票据兑换，与 /forgot 同理。
    { path: '/sso/callback', name: 'sso-callback', component: () => import('@/views/auth/SsoCallbackView.vue') },
    // 扫码登录确认页（手机端）：桌面二维码内容指向这里。已登录→确认授权；
    // 未登录→引导先登录（redirect 记住本页）。不加 guest 同理。
    { path: '/qr/:token', name: 'qr-confirm', component: () => import('@/views/auth/QrConfirmView.vue') },
    // 不加 guest：已登录用户点邮件里的 /forgot?token=xxx 必须能完成重置，
    // 否则会被守卫直接送到 /chat、把令牌丢掉
    { path: '/forgot', name: 'forgot', component: () => import('@/views/auth/ForgotView.vue') },
    // 邮件模板里的重置链接是 /app/reset?token=xxx（模板在腾讯云 SES 审核过后固定，
    // 不能改），这里给同一页加个别名，免得用户点邮件链接落到 404 再被兜底到 /chat。
    { path: '/reset', name: 'reset', component: () => import('@/views/auth/ForgotView.vue') },
    // 公告/通知邮件里的 /app/notice/<片段>：站内公告写进系统会话，没有独立详情页，
    // 统一回落到聊天首页（保留路径以免出现 404 观感）。
    { path: '/notice/:pathMatch(.*)*', name: 'notice', redirect: '/chat' },
    // 设置：公开（未登录时仅可改外观）
    {
      path: '/settings',
      name: 'settings',
      component: () => import('@/views/settings/SettingsView.vue'),
    },
    // 法律文档：公开可访问（登录前后都能打开）
    {
      path: '/terms',
      name: 'terms',
      component: () => import('@/views/legal/LegalView.vue'),
      meta: { legal: 'terms' },
    },
    {
      path: '/privacy',
      name: 'privacy',
      component: () => import('@/views/legal/LegalView.vue'),
      meta: { legal: 'privacy' },
    },
    { path: '/chat', name: 'chat', component: () => import('@/views/chat/ChatLayout.vue'), meta: { requiresAuth: true } },
    // 用户插件注册的全站页面（SDK v3 addPage/setPage）
    {
      path: '/plugin/:pluginId/:pageId',
      name: 'plugin-page',
      component: () => import('@/views/chat/PluginPageView.vue'),
      meta: { requiresAuth: true },
    },
    // 服务端插件清单里声明的全站页面（管理员安装）
    {
      path: '/plugin-server/:pluginId/:pageId',
      name: 'server-plugin-page',
      component: () => import('@/views/chat/ServerPluginPageView.vue'),
      meta: { requiresAuth: true },
    },
    // 群邀请落地页：未登录时先跳登录，登录后回到这里
    {
      path: '/join/:token',
      name: 'join',
      component: () => import('@/views/chat/JoinView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/admin',
      name: 'admin',
      component: () => import('@/views/admin/AdminView.vue'),
      meta: { requiresAuth: true, requiresAdmin: true },
    },
    { path: '/', redirect: '/chat' },
    { path: '/:pathMatch(.*)*', redirect: '/chat' },
  ],
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  if (to.meta.requiresAuth && !auth.token) {
    return { name: 'login', query: to.fullPath === '/chat' ? {} : { redirect: to.fullPath } }
  }
  // 已登录用户访问 /login 直接进聊天页；但旧站迁移链接（带一次性 token & key）例外——
  // 否则本机残留的旧登录态会把迁移票据挡掉，用户永远换不到新账号。
  if (to.meta.guest && auth.token && !(to.query.token && to.query.key)) return { name: 'chat' }
  if (to.meta.requiresAdmin) {
    // auth.user 只是内存态：刷新或直接访问 /admin 时它是空的，
    // 直接判 role 会把有权限的人挡回聊天页（表现为「后台进不去」）。
    // 有 token 就先补一次资料再判。
    if (!auth.user && auth.token) {
      try {
        await auth.fetchMe()
      } catch {
        /* 令牌失效由请求拦截器统一处理 */
      }
    }
    if (auth.user?.role !== 'admin') return { name: 'chat' }
  }
})

export default router
