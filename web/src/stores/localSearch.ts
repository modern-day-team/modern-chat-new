import type { Message } from '@/types/proto'

/**
 * 本地消息搜索的匹配原语。
 *
 * 搜索是「每敲一个字扫一遍」的热路径：侧栏全局搜索会扫遍内存里所有会话的消息，
 * 单会话搜索还要叠加 IndexedDB 缓存。原实现在循环里对每条消息调用
 * `content.toLowerCase()`，等于按「消息数 × 按键数」分配临时字符串——4 万条消息
 * 敲 5 个字就是 20 万次小写转换，全部落在主线程上。
 *
 * 这里按消息对象缓存「小写正文」，并用内容字符串的引用做失效判定：
 * 消息被编辑、解密回填、重新拉取都会换成新的字符串实例，缓存随之失效，
 * 不会拿旧明文去匹配新内容。缓存挂在 WeakMap 上，消息被裁掉后自然回收。
 */

interface LowerCacheEntry {
  /** 生成小写串时的正文引用，用于判断正文是否已被改写。 */
  src: string
  /** 小写后的正文。 */
  lower: string
}

// 用 id 做键（可搜索消息保证 id>0）：WeakMap 的键查找在热循环里比 Map 慢一倍以上，
// 而 id 在单个客户端内唯一。超过上限整表清空，避免长会话无限增长。
const lowerById = new Map<number, LowerCacheEntry>()
const LOWER_CACHE_MAX = 20000 // 约 2-4MB 上限，超出整表清空

/** 正文是否包含关键词（`keywordLower` 必须是已 trim + 小写的关键词）。 */
export function contentMatches(message: Message, keywordLower: string): boolean {
  if (!keywordLower) return false
  const content = message.content
  if (!content) return false

  // 负数 id 是本地乐观消息，不参与搜索；这里直接算，避免不同会话的负数 id 撞键
  if (message.id <= 0) return content.toLowerCase().includes(keywordLower)

  const hit = lowerById.get(message.id)
  if (hit && hit.src === content) return hit.lower.includes(keywordLower)

  const lower = content.toLowerCase()
  if (lowerById.size >= LOWER_CACHE_MAX) lowerById.clear()
  lowerById.set(message.id, { src: content, lower })
  return lower.includes(keywordLower)
}

/**
 * 一条消息能否参与本地搜索（只看已落库、未撤回、已解密的文本消息）。
 *
 * 抽出来是因为内存列表与 IndexedDB 缓存两处都要用同一套口径，
 * 早前两处各写一份，改动时容易只改一边。
 */
export function searchableMessage(message: Message): boolean {
  if (message.id <= 0 || message.isRecalled || message.pending) return false
  if (message.msgType !== 'text') return false
  const content = message.content
  if (!content) return false
  return !content.startsWith('enc1.') && !content.startsWith('enc2.')
}