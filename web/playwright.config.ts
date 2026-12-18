import { defineConfig, devices } from '@playwright/test'

/**
 * 前端 E2E 配置。
 *
 * 定位是「浏览器级冒烟」而不是全链路回归：
 *   - 只跑真浏览器里能验证、而 Vitest + happy-dom 覆盖不到的东西（应用能否启动、
 *     路由守卫是否生效、有没有未捕获异常）；
 *   - 不依赖后端与 MySQL——所有 /api 请求用 page.route 打桩，因此 CI 里不需要
 *     起服务栈，也不会因为数据库状态不同而忽红忽绿。
 *
 * 想验证真实后端行为的场景（发消息落库、E2EE 双端）属于集成/E2E 的另一层，
 * 需要 MySQL + 后端进程，不放进这个 job。
 */
export default defineConfig({
  testDir: './e2e',
  // 冒烟用例之间无共享状态，但同机并行起多个 dev server 没意义，串行更省资源。
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  // 本地不重试（失败就是要修），CI 重试一次以吸收 dev server 首启动抖动。
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [['list'], ['github']] : [['list']],
  timeout: 30_000,
  // vite dev server 是按需编译的：首次访问某个路由要现场 transform 一堆 SFC，
  // 冷启动时 5s 不够会把「编译慢」误报成「白屏」。15s 给足余量，
  // 真正的渲染失败仍然会在超时后失败（不会变成 false green）。
  expect: { timeout: 15_000 },
  use: {
    // 应用的 vite base 是 /app/（与官网同域共存），baseURL 必须带上，否则 /login 会落到站点根。
    baseURL: 'http://localhost:5199/app/',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    // 本项目没有需要跨域 cookie 的场景，显式关掉可减少不稳定性来源。
    ignoreHTTPSErrors: true,
  },
  // channel: 'chromium' 用完整 Chromium 而不是默认的 headless shell：
  // 一是 CI 少下 90 MB 的 shell，二是冒烟跑在与真实浏览器更接近的渲染路径上。
  //
  // 本地想跳过 ~150 MB 的浏览器下载时，可以用系统已装的 Chrome：
  //   PW_CHANNEL=chrome npm run test:e2e
  // CI 保持默认（bundled chromium），保证与开发机无关的确定性。
  projects: [
    {
      name: 'chromium',
      use: { ...devices['Desktop Chrome'], channel: (process.env.PW_CHANNEL ?? 'chromium') as 'chromium' },
    },
  ],
  webServer: {
    // 用 dev server 而不是 preview：preview 需要先 build（多花 30s+），
    // 而冒烟要验证的是「源码能否在浏览器里跑起来」。
    command: 'npm run dev -- --port 5199 --strictPort',
    // 必须用 localhost 而不是 127.0.0.1：本机 Node 解析 localhost 优先 ::1，
    // vite 默认只监听该地址，用 IPv4 探测会一直超时。
    url: 'http://localhost:5199/app/',
    reuseExistingServer: !process.env.CI,
    timeout: 120_000,
    stdout: 'ignore',
    stderr: 'pipe',
  },
})
