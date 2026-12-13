import type { GlobalConfigProvider } from 'tdesign-vue-next'

import type { Lang } from './index'

let enConfig: GlobalConfigProvider | null = null
let pending: Promise<GlobalConfigProvider | null> | null = null

/**
 * TDesign 组件库内部文案（分页、空态、表单校验等）的语言包。
 *
 * TDesign 的 core 已自带 zh_CN 作为默认 globalConfig，中文界面无需任何额外资源；
 * 旧实现把 zh_CN 与 en_US 都静态 import 进入口——zh_CN 与内置默认完全重复，
 * en_US 约 50KB 源码（gzip ~5KB）也白下。这里只对英文按需加载，并缓存结果；
 * 语言切回中文时返回 null，回落到组件库内置默认。
 */
export function loadTDesignLocale(lang: Lang): Promise<GlobalConfigProvider | null> {
  if (lang !== 'en-US') return Promise.resolve(null)
  if (enConfig) return Promise.resolve(enConfig)
  if (!pending) {
    pending = import('tdesign-vue-next/es/locale/en_US')
      .then((mod) => {
        // locale 包内的数组是只读字面量类型，与 GlobalConfigProvider 的可变类型不一致
        enConfig = mod.default as unknown as GlobalConfigProvider
        return enConfig
      })
      .catch(() => {
        // 加载失败不缓存：下次切换语言还会重试；本次回落到内置中文
        pending = null
        return null
      })
  }
  return pending
}