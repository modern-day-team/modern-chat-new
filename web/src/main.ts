import { createApp } from 'vue'
import { createPinia } from 'pinia'

import App from './App.vue'
import router from './router'
import i18n from './i18n'
import { installSingleVideoPlayback } from './composables/singleVideoPlayback'
import { configureUploadDeps } from './api/upload'
import { MessagePlugin } from './components/ui/feedback'
import { configureHttpDeps } from './core/network/http'
import { clientRequestHeaders } from './lib/clientIdentity'
import { setNoticeHandler } from './lib/notice'
import { usePrefsStore } from './stores/prefs'
import { useSiteStore } from './stores/site'

// 设计令牌（--td-* 现为项目自有，见 assets/tokens.css）+ 全局样式。
// 不注册任何组件库插件：UI 控件都在 SFC 内按需 import（components/ui/Ui*），无全局开销。
import './assets/tokens.css'
import './assets/main.css'
// 栅格系统：项目组四端共用，本文件是唯一真源（见 docs/frontend/UI设计方案.md §3.6）
import './assets/grid.css'
// UnoCSS 工具类最后引入：迁移期需要用原子类覆盖存量组件的默认观感
import 'virtual:uno.css'

const app = createApp(App)
const pinia = createPinia()

// 传输层（core/network/http）不做 UA 解析 / 设备 ID / 版本号：客户端标识由应用层注入
configureHttpDeps({ clientHeaders: clientRequestHeaders() })

// UI 轻提示经 lib/notice 窄接口注入：stores / composables 不反向依赖 UI 层
setNoticeHandler((kind, input) => MessagePlugin[kind](input))

app.use(pinia)
app.use(i18n)
app.use(router)

// 上传层（api/upload）不得反向依赖应用层：站点开关、文案与本地缓存由这里注入
configureUploadDeps({
  relayFallback: () => useSiteStore().config.uploadRelayFallback === true,
  translate: key => i18n.global.t(key),
  cacheBlob: async (url, blob) => {
    // IndexedDB 上传缓存按需加载，不进首屏静态依赖图；缓存失败不影响上传结果。
    try {
      const { cacheUploadedBlob } = await import('./composables/uploadCache')
      await cacheUploadedBlob(url, blob)
    } catch {
      /* 忽略 */
    }
  },
})

// 外观偏好：先应用主题与 <html lang>，避免首屏闪烁
const prefs = usePrefsStore(pinia)
prefs.init()

installSingleVideoPlayback()

app.mount('#app')

// PWA：生产环境注册 Service Worker（缓存静态资源，断网时保留应用外壳）
// 部署在 /app/ 下：注册路径与 scope 都要带 base（scope 默认取脚本所在目录，天然是 /app/），
// 不注册根路径的 SW，避免影响站点根路径的官网。
//
// 迁移清理（一次性）：旧版本把 SW 注册在站点根（scope '/'）。迁到 /app/ 后
// 根路径的 /sw.js 已不存在，浏览器拿不到更新，那个旧 SW 会一直控制 / 与 /app/：
// 断网时它会把缓存的旧聊天首页当成官网返回。所以这里主动注销所有 scope 不在
// 当前 base 下的注册——只影响本域，不会动官网自己的任何东西。
if (import.meta.env.PROD && 'serviceWorker' in navigator) {
  navigator.serviceWorker
    .getRegistrations()
    .then((regs) => {
      regs.forEach((reg) => {
        const scope = new URL(reg.scope).pathname
        if (!scope.startsWith(import.meta.env.BASE_URL)) void reg.unregister()
      })
    })
    .catch(() => {
      /* 取不到注册列表不影响后续注册 */
    })
}

if (import.meta.env.PROD && 'serviceWorker' in navigator) {
  window.addEventListener('load', () => {
    navigator.serviceWorker
      .register(`${import.meta.env.BASE_URL}sw.js`, { scope: import.meta.env.BASE_URL })
      .catch(() => {
        /* 注册失败不影响正常使用 */
      })
  })
}
