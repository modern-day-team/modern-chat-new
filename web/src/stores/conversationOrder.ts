import type { Conversation } from '@/types/proto'

/**
 * 会话列表排序口径：置顶优先，其余按最后消息时间倒序。
 *
 * 同一毫秒内创建的消息用 id 倒序兜底，保证增量插入与全量排序结果一致。
 */
export function compareConversationOrder(a: Conversation, b: Conversation): number {
  const pinnedDelta = Number(b.pinned === true) - Number(a.pinned === true)
  if (pinnedDelta !== 0) return pinnedDelta
  const at = a.lastMessageAt ?? ''
  const bt = b.lastMessageAt ?? ''
  if (at !== bt) return at > bt ? -1 : 1
  return b.id - a.id
}

/** 全量排序只用于初次加载/结构重建；系统公告会话不进入侧栏顺序缓存。 */
export function sortSidebarConversations(list: readonly Conversation[]): Conversation[] {
  return list.filter((conv) => conv.type !== 3).sort(compareConversationOrder)
}

/**
 * 把一个会话移动/插入到已排序数组的正确位置。
 *
 * WS 消息只推进一个会话的 lastMessageAt，store 在这个写入口直接调用本函数，
 * 每帧成本是 O(n) 的定位 + O(log n) 的二分 + 一次 splice，不再对整表 sort，
 * 也不再由侧栏 computed 扫描所有会话创建 Map。未变化的 Conversation 引用
 * 保持稳定，配合 ConversationRow 可跳过其余行的模板更新。
 */
export function insertConversationOrder(ordered: Conversation[], conv: Conversation): void {
  const previous = ordered.findIndex((item) => item.id === conv.id)
  if (previous >= 0) ordered.splice(previous, 1)
  if (conv.type === 3) return

  let low = 0
  let high = ordered.length
  while (low < high) {
    const mid = (low + high) >>> 1
    const candidate = ordered[mid]
    if (!candidate) break
    if (compareConversationOrder(candidate, conv) <= 0) low = mid + 1
    else high = mid
  }
  ordered.splice(low, 0, conv)
}
