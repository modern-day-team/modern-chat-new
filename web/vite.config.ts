import { execSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { fileURLToPath, URL } from 'node:url'

import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'
import vueDevTools from 'vite-plugin-vue-devtools'
import UnoCSS from 'unocss/vite'

const pkg = JSON.parse(readFileSync(new URL('./package.json', import.meta.url), 'utf8')) as {
  version: string
}
let gitCommit = 'unknown'
try {
  gitCommit = execSync('git rev-parse --short HEAD', { cwd: fileURLToPath(new URL('.', import.meta.url)) })
    .toString()
    .trim()
} catch {
  /* 无 git 元数据时保留 unknown */
}

// https://vite.dev/config/
export default defineConfig(({ mode }) => ({
  // 部署在 https://<站点>/app/ 下（根路径留给官网），dev / preview / build 统一走同一 base，
  // 避免「开发时正常、上线后资源 404」。站内跳转统一用 import.meta.env.BASE_URL 前缀；
  // /api、/ws、/uploads、/_dl 是服务端同源根路径，保持绝对路径不变。
  base: '/app/',
  // 前端版本写进 bundle：设置页不再显示后端的 dev/unknown
  define: {
    __WEB_VERSION__: JSON.stringify(pkg.version),
    __WEB_COMMIT__: JSON.stringify(gitCommit),
  },
  // devtools 仅开发启用：生产构建不应包含它（体积与运行时开销）
  plugins: [vue(), UnoCSS(), ...(mode === 'development' ? [vueDevTools()] : [])],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  server: {
    proxy: {
      '/api': 'http://localhost:8080',
      // 上传的图片/语音由后端静态服务提供；不代理的话 <img src="/uploads/...">
      // 会打到 dev server 上 404（图片消息区域空着但不报错，很难排查）
      '/uploads': 'http://localhost:8080',
      '/ws': {
        target: 'ws://localhost:8080',
        ws: true,
      },
    },
  },
  // preview（生产构建预览）默认不带代理，导致本地跑 preview 时接口全 404，
  // 也就无法测量真实的生产性能。这里与 dev 保持一致。
  preview: {
    proxy: {
      '/api': 'http://localhost:8080',
      '/uploads': 'http://localhost:8080',
      '/ws': {
        target: 'ws://localhost:8080',
        ws: true,
      },
    },
  },
  build: {
    rollupOptions: {
      output: {
        // 框架核心独立；虚拟列表拆到低频 chunk；Naive UI 随引用它的路由/异步 chunk 分包（认证、后台、声明式），避免聊天首屏被后台表格依赖拖大。
        manualChunks(id: string) {
          if (!id.includes('node_modules')) return
          if (/node_modules\/(vue|vue-router|pinia|vue-i18n|@vue)\//.test(id)) return 'vendor'
          if (/node_modules\/vue-virtual-scroller\//.test(id)) return 'virtual-scroller'
        },
      },
    },
  },
  test: {
    // 只跑 src 下的 Vitest 单测；e2e/ 是 Playwright 浏览器冒烟（npm run test:e2e），
    // 默认的 include 会匹配到 *.spec.ts，导致两个 runner 互相抢同一批用例。
    include: ['src/**/*.test.ts'],
    exclude: ['e2e/**', 'node_modules/**', 'dist/**'],
  },
}))
