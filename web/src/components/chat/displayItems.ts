import { formatDateLabel } from '@/composables/format'
import type { Message } from '@/types/proto'
import { recallNoticeVisible } from '@/lib/messageRules'

export interface DisplayItem {
  key: string
  kind: 'date' | 'msg'
  label?: string
  msg?: Message
}

const DISPLAY_ITEM_CACHE_SOFT_LIMIT = 2000

/**
 * 消息流虚拟列表 item 构建器。
 *
 * 新消息到达时 Vue computed 会重新执行；如果每次都新建全部 DisplayItem，
 * DynamicScroller 会把整份列表判成新数据。这里按稳定 key 复用 item 对象，
 * 只替换真正变化的 msg 引用，避免 800 条缓存会话在每条消息到达时产生
 * 800+ 个新对象。日期分隔项少，标签仍每次刷新以支持切换语言。
 */
export class DisplayItemBuilder {
  private readonly items = new Map<string, DisplayItem>()
  private readonly dateKeys = new Map<string, string>()

  build(
    messages: readonly Message[],
    now: number,
    todayLabel: string,
    yesterdayLabel: string,
  ): DisplayItem[] {
    const out: DisplayItem[] = []
    let lastDate = ''
    for (const msg of messages) {
      // 过期（或无时间的）撤回提示：整条从聊天记录里移除
      if (!recallNoticeVisible(msg, now)) continue
      const date = this.dateKey(msg.createdAt)
      if (date !== lastDate) {
        lastDate = date
        const key = `date-${date}`
        let item = this.items.get(key)
        if (!item || item.kind !== 'date') {
          item = { key, kind: 'date' }
          this.items.set(key, item)
        }
        item.label = formatDateLabel(msg.createdAt, todayLabel, yesterdayLabel)
        out.push(item)
      }
      const key = msg.clientMsgId || `msg-${msg.id}`
      let item = this.items.get(key)
      if (!item || item.kind !== 'msg') {
        item = { key, kind: 'msg' }
        this.items.set(key, item)
      }
      item.msg = msg
      out.push(item)
    }
    // 大量历史上翻/裁剪后才需要清理；用活跃 key 集合避免误删仍被引用的对象。
    if (this.items.size > DISPLAY_ITEM_CACHE_SOFT_LIMIT) {
      const live = new Set(out.map((item) => item.key))
      for (const key of this.items.keys()) {
        if (!live.has(key)) this.items.delete(key)
      }
    }
    return out
  }

  private dateKey(ts: string): string {
    let value = this.dateKeys.get(ts)
    if (value === undefined) {
      value = new Date(ts).toDateString()
      if (this.dateKeys.size > 5000) this.dateKeys.clear()
      this.dateKeys.set(ts, value)
    }
    return value
  }
}
