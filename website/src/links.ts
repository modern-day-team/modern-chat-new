/**
 * 站外链接与版本号集中管理。
 * 版本号同时被 scripts/check-version.sh 校验（以 CHANGELOG 最新正式版为基准），
 * 发版时此处与 HomeView 的 Hero 徽标、package.json 一起改。
 */
export const VERSION = '0.19.0'

export const REPO = 'https://github.com/modern-day-team/modern-chat-new'
export const BRANCH = 'main'
export const RELEASES = `${REPO}/releases`
export const LICENSE_URL = `${REPO}/blob/${BRANCH}/LICENSE`

/**
 * 桌面客户端（Electron + Rust 内核）仓库与当前发布版本。
 * 升级客户端版本时只改 DESKTOP_VERSION：安装包文件名、下载地址与发布页链接都由它派生
 * （文件命名规则见客户端仓库 README：Modern-chat-Desktop_{系统}_{架构}_{版本}）。
 */
export const DESKTOP_REPO = 'https://github.com/modern-day-team/Modern-chat-new-Desktop'
export const DESKTOP_VERSION = 'V0.2.0'
export const DESKTOP_RELEASE = `${DESKTOP_REPO}/releases/tag/${DESKTOP_VERSION}`
export const DESKTOP_DOWNLOAD_BASE = `${DESKTOP_REPO}/releases/download/${DESKTOP_VERSION}`

/** 生产服务器一键安装（无需 Go / Node / git） */
export const INSTALL_CMD = `curl -fsSL ${REPO}/raw/${BRANCH}/scripts/install.sh | bash`

/**
 * 聊天应用入口：同源子路径 /app/。
 * 官网与聊天前端部署在同一个域名下——根路径是官网（纯静态、hash 路由），
 * /app/ 才是聊天 SPA（vite base '/app/'、history 路由）。
 * 写成同源绝对路径而不是外部域名，这样切换域名时不用改代码。
 */
/**
 * 开发环境两个 Vite server 分立：官网在 :5174，聊天应用在 :5173。
 * 若仍写 /app/，会被官网 dev server 的 history fallback 接住并跳回首页。
 * 生产由 nginx 把同源 /app/ 指向聊天 SPA，保持 /app/ 不变。
 */
export const CHAT_APP = import.meta.env.DEV
  ? `${location.protocol}//${location.hostname}:5173/app/`
  : '/app/'
