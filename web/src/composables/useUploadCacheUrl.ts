import { onBeforeUnmount, ref, watch } from 'vue'
import {
  acquireCachedObjectURL,
  peekCachedObjectURL,
  releaseCachedObjectURL,
} from './uploadCache'

/**
 * 把"消息里的媒体 URL"解析为"实际渲染地址"：命中发送端本地缓存时返回 blob:
 * 地址，否则原样返回远端 URL。
 *
 * 保守策略：
 *   - 首帧优先同步命中（上传后本会话内已预热），命中则完全不发网络请求；
 *   - 未同步命中则先按原 URL 渲染（与旧行为一致、不会白屏），后台再查一次
 *     IndexedDB，命中且组件仍在渲染该 URL 时替换为 blob: 地址；
 *   - URL 变化或组件卸载时精确释放一次引用；任何异常静默回退远端 URL。
 */
export function useUploadCacheUrl(source: () => string | undefined) {
  const resolved = ref('')
  // 本组件当前持有的引用（按 URL），卸载/切换时归还。
  let heldUrl: string | null = null
  let currentUrl = ''
  let disposed = false

  const releaseHeld = () => {
    if (heldUrl) {
      releaseCachedObjectURL(heldUrl)
      heldUrl = null
    }
  }

  const load = async (url: string) => {
    if (url === currentUrl && (heldUrl === url || resolved.value === url)) return
    releaseHeld()
    currentUrl = url
    if (!url) {
      resolved.value = ''
      return
    }
    const peeked = peekCachedObjectURL(url)
    if (peeked) {
      heldUrl = url
      resolved.value = peeked
      return
    }
    resolved.value = url
    const objectUrl = await acquireCachedObjectURL(url)
    if (disposed || currentUrl !== url) {
      if (objectUrl) releaseCachedObjectURL(url)
      return
    }
    if (!objectUrl) return
    heldUrl = url
    resolved.value = objectUrl
  }

  watch(source, (value) => void load(value || ''), { immediate: true })

  onBeforeUnmount(() => {
    disposed = true
    releaseHeld()
  })

  return resolved
}
