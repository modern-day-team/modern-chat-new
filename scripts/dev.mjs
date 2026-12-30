#!/usr/bin/env node
/**
 * 本地开发一键启动：一条命令并行拉起后端与前端（可选官网）。
 *
 * 为什么需要它：本地开发原本要开三个终端分别 `go run ./cmd/server`、`npm run dev`，
 * 改后端代码还得手动 Ctrl+C 重启。这个脚本把日常开发循环压成一条命令：
 *   - server：监听 server/ 下源码改动，先 `go build` 成功再替换进程（编译失败时旧进程继续
 *     提供服务，错误直接打在终端，修复保存后自动重试）；单元测试改动不触发重启。
 *   - web / website：直接起 Vite dev server（HMR 自带），输出统一加 `[web]` / `[website]` 前缀。
 *   - 启动前检查端口占用、node_modules / server/.env 是否就绪，失败时给明确提示而不是一串栈。
 *   - Ctrl+C 结束整棵进程树（Windows 用 taskkill /T，POSIX 用独立进程组），不留孤儿进程。
 *
 * 不依赖 air 等第三方工具，只用 Node 内置模块；跨 Windows（Git Bash / PowerShell）与 Linux。
 *
 * 用法（任意目录执行，脚本自动定位仓库根）：
 *   node scripts/dev.mjs                     # 默认 server + web
 *   node scripts/dev.mjs all                 # server + web + website
 *   node scripts/dev.mjs web                 # 只起前端（后端自己另开）
 *   node scripts/dev.mjs server --no-watch   # 只起后端，且不监听改动
 *   node scripts/dev.mjs --help
 */
import { spawn, spawnSync } from 'node:child_process'
import { existsSync, renameSync, rmSync, watch } from 'node:fs'
import net from 'node:net'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const IS_WIN = process.platform === 'win32'
const COLOR = !process.env.NO_COLOR && Boolean(process.stdout.isTTY)

const TARGET_NAMES = ['server', 'web', 'website']
const TARGETS = {
  server: { port: 8080, color: 36, url: 'http://localhost:8080' },
  web: { port: 5173, color: 32, url: 'http://localhost:5173/app/' },
  website: { port: 5174, color: 35, url: 'http://localhost:5174/' },
}

const started = []
let shuttingDown = false

// ===== 输出 =====

function tagWrite(name, line, stream = process.stdout) {
  const color = name === 'dev' ? 90 : (TARGETS[name]?.color ?? 90)
  const prefix = COLOR ? `\x1b[${color}m[${name}]\x1b[0m ` : `[${name}] `
  stream.write(`${prefix}${line}\n`)
}

/** 把子进程输出按行切分后加前缀转发，避免半行粘在一起。 */
function pipeLines(stream, name, target = process.stdout) {
  if (!stream) return
  let buffer = ''
  stream.setEncoding('utf8')
  stream.on('data', (chunk) => {
    buffer += chunk
    let idx = buffer.indexOf('\n')
    while (idx >= 0) {
      const line = buffer.slice(0, idx).replace(/\r$/, '')
      buffer = buffer.slice(idx + 1)
      tagWrite(name, line, target)
      idx = buffer.indexOf('\n')
    }
  })
  stream.on('end', () => {
    if (buffer.trim()) tagWrite(name, buffer.replace(/\r$/, ''), target)
  })
}

// ===== 参数与帮助 =====

function printHelp(stream = process.stdout) {
  const text = `用法：node scripts/dev.mjs [目标...] [选项]

目标（不传默认 server web）：
  server    后端 :8080（监听源码改动自动编译重启；编译失败旧进程继续运行）
  web       前端 :5173（Vite HMR）
  website   官网 :5174（Vite HMR）
  all       server + web + website

选项：
  --no-watch  关闭后端热重载（只构建启动一次）
  -h, --help  显示本帮助

示例：
  node scripts/dev.mjs                    # 后端（热重载）+ 前端
  node scripts/dev.mjs all                # 再加官网
  node scripts/dev.mjs web                # 只起前端
  node scripts/dev.mjs server --no-watch  # 只起后端，不监听改动
`
  stream.write(text)
}

function parseArgs(argv) {
  const selected = new Set()
  let watchEnabled = true
  for (const arg of argv) {
    if (arg === '-h' || arg === '--help') return { help: true }
    if (arg === '--no-watch') watchEnabled = false
    else if (arg === 'all') TARGET_NAMES.forEach((name) => selected.add(name))
    else if (TARGET_NAMES.includes(arg)) selected.add(arg)
    else {
      tagWrite('dev', `未知参数：${arg}`, process.stderr)
      printHelp(process.stderr)
      process.exit(2)
    }
  }
  if (selected.size === 0) {
    selected.add('server')
    selected.add('web')
  }
  return { targets: TARGET_NAMES.filter((name) => selected.has(name)), watchEnabled, help: false }
}

// ===== 环境检查 =====

function hasCommand(command, args = ['--version']) {
  const result = spawnSync(command, args, { stdio: 'ignore' })
  return result.status === 0
}

function probePort(host, port) {
  return new Promise((resolvePromise) => {
    const socket = net.connect({ host, port })
    const finish = (inUse) => {
      socket.removeAllListeners()
      socket.destroy()
      resolvePromise(inUse)
    }
    socket.setTimeout(500, () => finish(false))
    socket.once('connect', () => finish(true))
    socket.once('error', () => finish(false))
  })
}

/** 127.0.0.1 与 ::1 都探一次：Vite 可能只监听 IPv6 的 localhost。 */
async function portInUse(port) {
  for (const host of ['127.0.0.1', '::1']) {
    if (await probePort(host, port)) return true
  }
  return false
}

function stopProcess(proc, grouped) {
  return new Promise((resolvePromise) => {
    if (!proc || proc.exitCode !== null) return resolvePromise()
    if (IS_WIN) {
      // Windows 下 child.kill 只结束外层进程，vite 自身的 esbuild 子进程会残留占住端口
      spawnSync('taskkill', ['/pid', String(proc.pid), '/T', '/F'], { stdio: 'ignore' })
      return resolvePromise()
    }
    let done = false
    let forceTimer = null
    const finish = () => {
      if (done) return
      done = true
      if (forceTimer) clearTimeout(forceTimer)
      resolvePromise()
    }
    proc.once('exit', finish)
    try {
      if (grouped) process.kill(-proc.pid, 'SIGTERM')
      else proc.kill('SIGTERM')
    } catch {
      finish()
      return
    }
    forceTimer = setTimeout(() => {
      try {
        if (grouped) process.kill(-proc.pid, 'SIGKILL')
      } catch {
        /* 进程已退出 */
      }
      finish()
    }, 3000)
  })
}

// ===== 后端：构建 + 热重载 =====

/** 只把源码类改动算作重启触发；data/logs 运行期产物与 _test.go 不重启。 */
function isServerSource(filename) {
  if (!filename) return true
  const rel = String(filename).replaceAll('\\', '/')
  if (rel === 'data' || rel.startsWith('data/') || rel === 'logs' || rel.startsWith('logs/')) return false
  if (rel.endsWith('_test.go')) return false
  if (rel.endsWith('.go')) return true
  if (rel.startsWith('migrations/') && rel.endsWith('.sql')) return true
  return rel === '.env'
}

function startServerTarget(watchEnabled) {
  const serverDir = join(ROOT, 'server')
  if (!hasCommand('go', ['version'])) {
    tagWrite('server', '找不到 go 命令，请先安装 Go 工具链（版本见 server/go.mod）', process.stderr)
    return null
  }
  if (!existsSync(join(serverDir, '.env'))) {
    tagWrite('server', 'server/.env 不存在：先 cp server/.env.example .env 并填 DB_DSN，否则启动会直接报错', process.stderr)
  }

  let watching = watchEnabled
  const ext = IS_WIN ? '.exe' : ''
  // 构建产物放系统临时目录：不污染工作区，也不用改 .gitignore。
  // 旧进程运行期间不能覆盖正在执行的 exe（Windows），所以先编到 .next，停旧进程后再换名。
  const currentExe = join(tmpdir(), `modernchat-dev-server${ext}`)
  const nextExe = join(tmpdir(), `modernchat-dev-server.next${ext}`)
  const cleanFiles = () => {
    for (const file of [currentExe, nextExe]) {
      try {
        rmSync(file, { force: true })
      } catch {
        /* Windows 进程刚退出时句柄可能尚未释放，留待下次启动清理 */
      }
    }
  }
  // Windows 上 exit 事件与文件句柄释放可能差几十毫秒，重试几次避免残留几十 MB 的临时 exe
  const cleanupFiles = async () => {
    for (let i = 0; i < 5; i += 1) {
      cleanFiles()
      if (!existsSync(currentExe) && !existsSync(nextExe)) return
      await new Promise((resolvePromise) => setTimeout(resolvePromise, 100))
    }
  }
  // 上一次被强杀（没走 Ctrl+C）可能残留同名可执行文件；此时它已不在运行，直接清掉
  cleanFiles()

  let child = null
  let restarting = false
  let pending = false
  let timer = null
  let stoppingForRestart = false
  let watcher = null

  const schedule = (delay = 180) => {
    if (!watching || shuttingDown) return
    clearTimeout(timer)
    timer = setTimeout(() => {
      void buildAndRun(false)
    }, delay)
  }

  const build = () =>
    new Promise((resolvePromise) => {
      const startedAt = Date.now()
      const proc = spawn('go', ['build', '-o', nextExe, './cmd/server'], {
        cwd: serverDir,
        stdio: ['ignore', 'pipe', 'pipe'],
      })
      let output = ''
      proc.stdout.setEncoding('utf8')
      proc.stderr.setEncoding('utf8')
      proc.stdout.on('data', (chunk) => (output += chunk))
      proc.stderr.on('data', (chunk) => (output += chunk))
      proc.once('error', (err) => resolvePromise({ ok: false, output: err.message, ms: 0 }))
      proc.once('exit', (code) =>
        resolvePromise({ ok: code === 0, output, ms: Date.now() - startedAt }),
      )
    })

  const stopChild = () =>
    new Promise((resolvePromise) => {
      if (!child || child.exitCode !== null) return resolvePromise()
      const proc = child
      stoppingForRestart = true
      const fallback = setTimeout(() => {
        try {
          proc.kill('SIGKILL')
        } catch {
          /* 已退出 */
        }
      }, 3000)
      proc.once('exit', () => {
        clearTimeout(fallback)
        resolvePromise()
      })
      try {
        proc.kill('SIGTERM')
      } catch {
        clearTimeout(fallback)
        resolvePromise()
      }
    })

  async function buildAndRun(initial) {
    if (restarting) {
      pending = true
      return
    }
    restarting = true
    try {
      if (!initial) tagWrite('server', '检测到源码改动，重新编译…')
      const result = await build()
      if (!result.ok) {
        tagWrite(
          'server',
          `编译失败（${result.ms}ms）${child ? '，旧进程继续提供服务' : ''}——修复后保存会自动重试`,
          process.stderr,
        )
        for (const line of result.output.trim().split(/\r?\n/)) {
          if (line) tagWrite('server', line, process.stderr)
        }
        if (!watching) {
          if (!child) cleanFiles()
          process.exitCode = 1
        }
        return
      }
      if (child) {
        await stopChild()
        child = null
        stoppingForRestart = false
      }
      // Windows 上旧进程退出后文件句柄可能晚几十毫秒才释放，删不掉就稍等再试
      for (let i = 0; i < 5; i += 1) {
        try {
          rmSync(currentExe, { force: true })
          break
        } catch {
          await new Promise((resolvePromise) => setTimeout(resolvePromise, 100))
        }
      }
      try {
        renameSync(nextExe, currentExe)
      } catch (err) {
        tagWrite('server', `替换可执行文件失败：${err.message}`, process.stderr)
        return
      }
      tagWrite('server', `编译成功（${result.ms}ms），启动服务 :8080`)

      const proc = spawn(currentExe, [], {
        cwd: serverDir,
        env: process.env,
        stdio: ['ignore', 'pipe', 'pipe'],
      })
      child = proc
      pipeLines(proc.stdout, 'server')
      pipeLines(proc.stderr, 'server', process.stderr)
      proc.once('error', (err) => tagWrite('server', `服务启动失败：${err.message}`, process.stderr))
      proc.once('exit', (code, signal) => {
        if (child === proc) child = null
        if (shuttingDown || stoppingForRestart) return
        // Ctrl+C / kill 可能同时送达父子进程：子进程先退时按整体结束处理，不报「意外退出」
        if (signal === 'SIGTERM' || signal === 'SIGINT' || code === 143 || code === 130) {
          if (watching) void shutdown(0)
          return
        }
        const reason = signal ?? `code=${code}`
        if (watching) {
          tagWrite('server', `服务退出（${reason}）；修改代码保存后会自动重新编译启动`, process.stderr)
        } else {
          tagWrite('server', `服务退出（${reason}）`, process.stderr)
          void cleanupFiles()
          if (!started.some((item) => item.name !== 'server')) process.exitCode = code && code !== 0 ? code : 1
        }
      })
    } catch (err) {
      tagWrite('server', `构建/重启异常：${err.message}`, process.stderr)
    } finally {
      restarting = false
      if (pending) {
        pending = false
        schedule(150)
      }
    }
  }

  if (watching) {
    try {
      watcher = watch(serverDir, { recursive: true }, (_event, filename) => {
        if (shuttingDown || !isServerSource(filename)) return
        schedule()
      })
      watcher.on('error', (err) => {
        tagWrite('server', `文件监听异常：${err.message}；改为单次启动`, process.stderr)
        watching = false
      })
    } catch (err) {
      tagWrite('server', `无法监听源码改动（${err.message}）；改为单次启动`, process.stderr)
      watching = false
    }
  }

  void buildAndRun(true)

  return {
    name: 'server',
    stop: async () => {
      clearTimeout(timer)
      watcher?.close()
      await stopChild()
      await cleanupFiles()
    },
  }
}

// ===== 前端 / 官网：直接起 Vite dev server =====

function startViteTarget(name, subdir) {
  const cwd = join(ROOT, subdir)
  const viteBin = join(cwd, 'node_modules', 'vite', 'bin', 'vite.js')
  if (!existsSync(viteBin)) {
    tagWrite(name, `${subdir}/node_modules 缺失（或依赖不完整），请先执行：cd ${subdir} && npm ci`, process.stderr)
    return null
  }

  // 直接 `node vite.js` 而不是 `npm run dev`：省掉 npm 启动开销，也不用处理 Windows .cmd 与 shell 引号
  const proc = spawn(process.execPath, [viteBin], {
    cwd,
    stdio: ['ignore', 'pipe', 'pipe'],
    detached: !IS_WIN,
    env: {
      ...process.env,
      ...(COLOR ? { FORCE_COLOR: '1' } : {}),
    },
  })
  pipeLines(proc.stdout, name)
  pipeLines(proc.stderr, name, process.stderr)
  proc.once('error', (err) => tagWrite(name, `启动失败：${err.message}`, process.stderr))
  proc.once('exit', (code, signal) => {
    if (shuttingDown) return
    if (signal === 'SIGTERM' || signal === 'SIGINT' || code === 143 || code === 130) {
      void shutdown(0)
      return
    }
    tagWrite(name, `已退出（${signal ?? `code=${code}`}）`, process.stderr)
    if (code && code !== 0) process.exitCode = code
  })

  return {
    name,
    stop: () => stopProcess(proc, !IS_WIN),
  }
}

// ===== 主流程 =====

async function main() {
  const { targets, watchEnabled, help } = parseArgs(process.argv.slice(2))
  if (help) {
    printHelp()
    return
  }

  const chosen = []
  for (const name of targets) {
    const spec = TARGETS[name]
    if (await portInUse(spec.port)) {
      tagWrite('dev', `端口 ${spec.port} 已被占用，跳过 ${name}（先释放端口，或只启动其它目标）`, process.stderr)
      continue
    }
    chosen.push(name)
  }
  if (chosen.length === 0) {
    tagWrite('dev', '没有可启动的目标', process.stderr)
    process.exitCode = 1
    return
  }

  for (const name of chosen) {
    const runner =
      name === 'server' ? startServerTarget(watchEnabled) : startViteTarget(name, name)
    if (runner) started.push(runner)
  }
  if (started.length === 0) {
    process.exitCode = 1
    return
  }

  const list = started.map((item) => item.name).join(' + ')
  const hot = started.some((item) => item.name === 'server') && watchEnabled ? '（后端热重载）' : ''
  tagWrite('dev', `启动 ${list}${hot}，Ctrl+C 结束全部`)
  for (const item of started) {
    const spec = TARGETS[item.name]
    tagWrite('dev', `${item.name} → ${spec.url}`)
  }

  const onSignal = () => {
    void shutdown(0)
  }
  process.once('SIGINT', onSignal)
  process.once('SIGTERM', onSignal)
}

async function shutdown(code) {
  if (shuttingDown) return
  shuttingDown = true
  tagWrite('dev', '正在结束全部进程…')
  // 兜底强制退出：正常停完则自然结束事件循环（让 stdout 刷完，避免 process.exit 截断最后几行日志）
  const forceExit = setTimeout(() => process.exit(code), 4000)
  await Promise.allSettled(started.map((item) => item.stop()))
  clearTimeout(forceExit)
  process.exitCode = code
}

main().catch((err) => {
  console.error(`[dev] ${err.message}`)
  process.exit(1)
})
