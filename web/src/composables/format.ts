/**
 * 时间与时长格式化集中出口。
 *
 * 重构前这些逻辑在 10+ 个组件里各自手写（HH:mm 的 padStart 出现过 5 次，
 * `toLocaleString` 出现过 3 次），既容易改漏也难保证口径一致。这里统一成
 * 纯函数：入参兼容 ISO 串 / 时间戳 / Date，非法时间一律返回空串或占位符，
 * 调用方不必再逐个判 NaN。
 */

/** 合法的日期入参。 */
type DateInput = string | number | Date

/** 统一入口：返回 Date，非法值返回 null（避免各处重复 Number.isNaN 判断）。 */
function toDate(v: DateInput | null | undefined): Date | null {
  if (v === null || v === undefined || v === '') return null
  const d = v instanceof Date ? v : new Date(v)
  return Number.isNaN(d.getTime()) ? null : d
}

const pad2 = (n: number): string => String(n).padStart(2, '0')

/** 今天/昨天/具体日期的比较用键（本地时区）。 */
function dayKey(d: Date): string {
  return `${d.getFullYear()}-${d.getMonth()}-${d.getDate()}`
}

/**
 * 判断是否今天 / 昨天 / 更早。
 * 返回 0=今天 1=昨天 -1=更早（非法时间也视为更早，交给调用方兜底）。
 */
export function dayOffset(d: Date): number {
  const now = new Date()
  if (dayKey(d) === dayKey(now)) return 0
  const y = new Date(now)
  y.setDate(now.getDate() - 1)
  return dayKey(d) === dayKey(y) ? 1 : -1
}

/** HH:mm（24 小时制）。 */
export function formatHm(v: DateInput | null | undefined): string {
  const d = toDate(v)
  if (!d) return ''
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`
}

/** M/D。 */
export function formatMonthDay(v: DateInput | null | undefined): string {
  const d = toDate(v)
  if (!d) return ''
  return `${d.getMonth() + 1}/${d.getDate()}`
}

/** M/D HH:mm。 */
export function formatMonthDayHm(v: DateInput | null | undefined): string {
  const d = toDate(v)
  if (!d) return ''
  return `${formatMonthDay(d)} ${formatHm(d)}`
}

/** YYYY/M/D HH:mm。 */
export function formatFullHm(v: DateInput | null | undefined): string {
  const d = toDate(v)
  if (!d) return ''
  return `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()} ${formatHm(d)}`
}

/** YYYY/M/D。 */
export function formatYmd(v: DateInput | null | undefined): string {
  const d = toDate(v)
  if (!d) return ''
  return `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()}`
}

/**
 * 后台列表用的完整时间：本地化字符串。
 * 非法时间回退为原始文本，空值给出 `—`，与后台表格的既有展示保持一致。
 */
export function formatLocaleDateTime(raw: string | null | undefined): string {
  if (!raw) return '—'
  const d = toDate(raw)
  return d ? d.toLocaleString() : raw
}

/**
 * 消息流日期分隔标签：今天 / 昨天 交给调用方传本地化文案，
 * 更早显示 YYYY/M/D（与重构前一致）。
 */
export function formatDateLabel(
  v: DateInput | null | undefined,
  todayLabel: string,
  yesterdayLabel: string,
): string {
  const d = toDate(v)
  if (!d) return ''
  const off = dayOffset(d)
  if (off === 0) return todayLabel
  if (off === 1) return yesterdayLabel
  return formatYmd(d)
}

/** mm:ss（语音、通话计时）。超过一小时按总分钟数显示，与既有行为一致。 */
export function formatDuration(sec: number): string {
  const s = Math.max(0, Math.round(sec))
  const m = Math.floor(s / 60)
  return `${pad2(m)}:${pad2(s % 60)}`
}
