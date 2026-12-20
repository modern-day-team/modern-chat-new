import { ApiError, http, rawFetch } from '../http'
import { seg } from './paths'
import type { AIMessage, ServerPluginPage } from './types'
import type { Plugin } from '@/types/proto'

export const pluginApi = {
  list: () => http.get<Plugin[]>('/plugins'),
  active: () => http.get<Plugin[]>('/plugins/active'),
  /** 下发插件 JS 代码（文本） */
  code: async (id: number): Promise<string> => {
    const res = await rawFetch(`/api/plugins/${id}/code`)
    if (!res.ok) return ''
    return res.text()
  },
  upload: (file: File) => {
    // .ts / .mts 交给服务端用 esbuild 转译；其余按 JS 原样入库
    const lang = /\.m?ts$/i.test(file.name) ? 'ts' : 'js'
    return rawFetch(
      `/api/plugins/upload?lang=${lang}`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/octet-stream' },
        body: file,
      },
      // 插件包可能较大：给上传留更长的超时，但仍要能超时退出
      60_000,
    ).then(async (res) => {
      const data = (await res.json().catch(() => ({}))) as Record<string, unknown>
      if (!res.ok) throw new ApiError(res.status, typeof data.error === 'string' ? data.error : '上传失败')
      return {
        plugin: data as unknown as Plugin,
        updated: res.headers.get('X-Plugin-Updated') === 'true',
        // 升级覆盖了权限 / 域名白名单：旧授权不能默认延续到新代码（见 PluginDrawer）
        permsChanged: res.headers.get('X-Plugin-Perms-Changed') === 'true',
        // 升级时服务端带回的旧版本号：确认框展示「版本过渡」，降级时额外警告
        oldVersion: res.headers.get('X-Plugin-Old-Version') || undefined,
      }
    })
  },
  /** URL 安装 / 升级（同名覆盖由服务端处理，updated / permsChanged 由响应头标记） */
  fromUrl: (url: string) =>
    rawFetch('/api/plugins/from-url', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ url }),
    }).then(async (res) => {
      const data = (await res.json().catch(() => ({}))) as Record<string, unknown>
      if (!res.ok) throw new ApiError(res.status, typeof data.error === 'string' ? data.error : '安装失败')
      return {
        plugin: data as unknown as Plugin,
        updated: res.headers.get('X-Plugin-Updated') === 'true',
        permsChanged: res.headers.get('X-Plugin-Perms-Changed') === 'true',
        oldVersion: res.headers.get('X-Plugin-Old-Version') || undefined,
      }
    }),
  setEnabled: (id: number, enabled: boolean) => http.patch<Plugin>(`/plugins/${id}`, { enabled }),
  remove: (id: number) => http.delete<{ ok: true }>('/plugins' + seg(id)),
}

/**
 * 用户插件服务端数据（SDK v3 api.data.*）：后端按「用户 + 插件记录 id + key」隔离。
 * 插件沙箱拿不到自己的 id，由宿主桥接层用 runtime.plugin.id 代入这里的 pluginId。
 */
export const pluginDataApi = {
  get: (pluginId: number, key: string) =>
    http.get<{ value: string }>(`/plugins/${pluginId}/data`, { key }),
  set: (pluginId: number, key: string, value: string) =>
    http.put<{ ok: true }>(`/plugins/${pluginId}/data`, { key, value }),
  remove: (pluginId: number, key: string) =>
    http.delete<{ ok: true }>('/plugins' + seg(pluginId) + '/data?key=' + encodeURIComponent(key)),
  keys: (pluginId: number) => http.get<{ keys: string[] }>(`/plugins/${pluginId}/data/keys`),
}

export const aiApi = {
  status: () => http.get<{ enabled: boolean; model: string }>('/ai/status'),
  chat: (messages: AIMessage[]) => http.post<{ content: string }>('/ai/chat', { messages }),
}

/** 全站服务端插件页面（登录用户可读） */
export const serverPluginApi = {
  pages: () => http.get<ServerPluginPage[]>('/server-plugins/pages'),
}

// ===== 站长后台 =====
