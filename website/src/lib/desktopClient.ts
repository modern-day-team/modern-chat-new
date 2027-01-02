/**
 * 桌面客户端（Modern Chat Desktop）下载：系统识别、安装包映射与线路测速。
 *
 * 安装包版本与下载基址来自 links.ts（升级客户端版本只改那一处）。
 * 测速用 no-cors 拉取，收到响应头就立即中止：GitHub Release 与多数加速代理不带
 * CORS 头，读不到响应体，但「首字节到达耗时」（含 DNS / TLS / 302 跳转）足以比较
 * 直连与代理哪条更快，而且不会把几十 MB 的安装包真的下载两遍。
 */
import { DESKTOP_DOWNLOAD_BASE, DESKTOP_VERSION } from '@/links'

export type DesktopOS = 'windows' | 'macos' | 'linux'
export type DesktopArch = 'x64' | 'arm64'
export type RouteId = 'direct' | 'gh-proxy' | 'ghproxy-net'

export interface DesktopAsset {
  os: DesktopOS
  arch: DesktopArch
  /** 安装包 / 磁盘映像 / AppImage 文件名（下载后可直接安装或运行） */
  file: string
  /** 同内容的 7z 便携包（解压即用的程序目录） */
  archive: string
  /** 主包体积（字节） */
  size: number
  /** 7z 包体积（字节） */
  archiveSize: number
}

const V = DESKTOP_VERSION

/** 与客户端仓库 V0.2.0 Release 的 12 个资产一一对应（体积取自 GitHub Release API） */
export const DESKTOP_ASSETS: readonly DesktopAsset[] = [
  {
    os: 'windows',
    arch: 'x64',
    file: `Modern-chat-Desktop_Windows_x86_64_${V}.exe`,
    archive: `Modern-chat-Desktop_Windows_x86_64_${V}.7z`,
    size: 90_924_492,
    archiveSize: 87_296_962,
  },
  {
    os: 'windows',
    arch: 'arm64',
    file: `Modern-chat-Desktop_Windows_arm64_${V}.exe`,
    archive: `Modern-chat-Desktop_Windows_arm64_${V}.7z`,
    size: 96_542_802,
    archiveSize: 87_533_994,
  },
  {
    os: 'macos',
    arch: 'arm64',
    file: `Modern-chat-Desktop_macOS_arm64_${V}.dmg`,
    archive: `Modern-chat-Desktop_macOS_arm64_${V}.7z`,
    size: 113_246_796,
    archiveSize: 74_182_846,
  },
  {
    os: 'macos',
    arch: 'x64',
    file: `Modern-chat-Desktop_macOS_x86_64_${V}.dmg`,
    archive: `Modern-chat-Desktop_macOS_x86_64_${V}.7z`,
    size: 117_993_649,
    archiveSize: 78_570_395,
  },
  {
    os: 'linux',
    arch: 'x64',
    file: `Modern-chat-Desktop_Linux_x86_64_${V}.AppImage`,
    archive: `Modern-chat-Desktop_Linux_x86_64_${V}.7z`,
    size: 122_619_804,
    archiveSize: 79_805_481,
  },
  {
    os: 'linux',
    arch: 'arm64',
    file: `Modern-chat-Desktop_Linux_arm64_${V}.AppImage`,
    archive: `Modern-chat-Desktop_Linux_arm64_${V}.7z`,
    size: 122_871_539,
    archiveSize: 77_619_470,
  },
]

export function findAsset(os: DesktopOS, arch: DesktopArch): DesktopAsset | undefined {
  return DESKTOP_ASSETS.find((a) => a.os === os && a.arch === arch)
}

export function formatSize(bytes: number): string {
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

export interface DetectedPlatform {
  os: DesktopOS | null
  arch: DesktopArch
  /** 手机 / 平板等移动设备：桌面客户端不支持，直接引导去发布页 */
  mobile: boolean
}

interface UADataLike {
  platform?: string
  mobile?: boolean
  getHighEntropyValues?: (hints: string[]) => Promise<{ architecture?: string; bitness?: string }>
}

interface NavigatorLike {
  userAgent?: string
  platform?: string
  userAgentData?: UADataLike
}

function currentNavigator(): NavigatorLike {
  if (typeof navigator === 'undefined') return {}
  return navigator as unknown as NavigatorLike
}

/**
 * 从 UA 推断系统与架构。
 * macOS 的 UA 一律写着 "Intel Mac OS X"，无法区分 Apple Silicon 与 Intel——
 * 这里先按 Apple Silicon 推断，Chromium 下再由 refineArch() 用高熵字段纠正，
 * 页面上另有架构切换按钮可手动改。
 */
export function detectPlatform(nav: NavigatorLike = currentNavigator()): DetectedPlatform {
  const ua = nav.userAgent ?? ''
  const uaPlatform = nav.userAgentData?.platform ?? ''

  const mobile =
    Boolean(nav.userAgentData?.mobile) || /Android|iPhone|iPad|iPod|Mobile|HarmonyOS/i.test(ua)
  if (mobile) return { os: null, arch: 'x64', mobile: true }

  let os: DesktopOS | null = null
  if (/Windows/i.test(ua) || /^Win/i.test(uaPlatform)) os = 'windows'
  else if (/Mac OS X|Macintosh/i.test(ua) || /^Mac/i.test(uaPlatform)) os = 'macos'
  else if (/CrOS/i.test(ua) || /Chrome OS/i.test(uaPlatform)) os = null
  else if (/Linux|X11/i.test(ua) || /^Linux/i.test(uaPlatform)) os = 'linux'

  let arch: DesktopArch = os === 'macos' ? 'arm64' : 'x64'
  if (/arm64|aarch64|armv8/i.test(ua)) arch = 'arm64'
  else if (/x86_64|Win64|WOW64|amd64/i.test(ua)) arch = 'x64'

  return { os, arch, mobile: false }
}

/** 读取 Chromium 的高熵架构字段（Apple Silicon / Windows on ARM 能被准确识别）；不支持时返回 null */
export async function refineArch(nav: NavigatorLike = currentNavigator()): Promise<DesktopArch | null> {
  const uad = nav.userAgentData
  const getHighEntropyValues = uad?.getHighEntropyValues
  if (!getHighEntropyValues) return null
  try {
    const v = await getHighEntropyValues.call(uad, ['architecture', 'bitness'])
    if (v.architecture === 'arm') return 'arm64'
    if (v.architecture === 'x86' && v.bitness === '64') return 'x64'
  } catch {
    /* 低版本浏览器不支持高熵字段：沿用 UA 推断 */
  }
  return null
}

/** 线路顺序：直连 GitHub + 两个常用加速代理（均只改前缀，后面接完整 Release 地址） */
const MIRRORS: readonly { id: RouteId; prefix: string }[] = [
  { id: 'direct', prefix: '' },
  { id: 'gh-proxy', prefix: 'https://gh-proxy.com/' },
  { id: 'ghproxy-net', prefix: 'https://ghproxy.net/' },
]

export interface DownloadRoute {
  id: RouteId
  url: string
}

/** 生成某条线路的下载地址（file 可以是安装包，也可以是 7z 便携包） */
export function routeUrl(id: RouteId, file: string): string {
  const direct = `${DESKTOP_DOWNLOAD_BASE}/${file}`
  const mirror = MIRRORS.find((m) => m.id === id)
  return mirror && mirror.prefix ? `${mirror.prefix}${direct}` : direct
}

export function downloadRoutes(file: string): DownloadRoute[] {
  return MIRRORS.map((m) => ({ id: m.id, url: routeUrl(m.id, file) }))
}

export interface ProbeResult {
  id: RouteId
  ok: boolean
  ms: number
}

const PROBE_TIMEOUT_MS = 4000

/** 探测单条线路的首字节延迟；超时或网络错误记为失败（不抛异常） */
export async function probeRoute(
  route: DownloadRoute,
  timeoutMs: number = PROBE_TIMEOUT_MS,
): Promise<ProbeResult> {
  const started = performance.now()
  const ctrl = new AbortController()
  const timer = setTimeout(() => ctrl.abort(), timeoutMs)
  try {
    await fetch(route.url, {
      mode: 'no-cors',
      cache: 'no-store',
      redirect: 'follow',
      signal: ctrl.signal,
    })
    return { id: route.id, ok: true, ms: Math.round(performance.now() - started) }
  } catch {
    return { id: route.id, ok: false, ms: Math.round(performance.now() - started) }
  } finally {
    clearTimeout(timer)
    // 响应头已到就中止：no-cors 读不到响应体，继续传输只会白耗流量
    ctrl.abort()
  }
}

/** 选最快线路：延迟最低的可用线路；全部失败时回退直连（并排顺序靠前者优先） */
export function pickFastest(results: ProbeResult[]): RouteId {
  const ok = results.filter((r) => r.ok).sort((a, b) => a.ms - b.ms)
  return ok.length ? ok[0].id : 'direct'
}
