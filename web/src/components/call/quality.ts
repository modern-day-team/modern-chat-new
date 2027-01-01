/**
 * 视频通话画质档位与自适应选择（纯逻辑，便于单测）。
 *
 * 档位设计：
 *   - 360P：默认档位 / 自动模式基线，640×360@24fps，发送码率上限 500 kbps
 *   - 720P：普通用户可手动切换的最高档，1280×720@30fps，上限 1.5 Mbps
 *   - 1080P：仅管理员 / 站长可选，1920×1080@30fps，上限 3 Mbps
 *
 * 「自动」模式以 360P 起步，按 WebRTC getStats 采到的网络状况（可用发送带宽、丢包、
 * RTT、编码器受限原因）升降档：连续 2 次采样达标才升一档（避免刚接通就抖上去），
 * 一旦拥塞 / 丢包立即降一档并冷却 20 秒（避免来回跳档），也就是「根据网络环境自动
 * 选择视频画质」。
 */
export type VideoTier = '360p' | '720p' | '1080p'
export type VideoQualityChoice = 'auto' | VideoTier

export interface VideoTierSpec {
  tier: VideoTier
  /** 采集约束里的理想宽度（像素） */
  width: number
  /** 采集约束里的理想高度（像素） */
  height: number
  frameRate: number
  /** 视频发送码率上限（bps） */
  maxBitrate: number
}

export const VIDEO_TIER_SPECS: Record<VideoTier, VideoTierSpec> = {
  '360p': { tier: '360p', width: 640, height: 360, frameRate: 24, maxBitrate: 500_000 },
  '720p': { tier: '720p', width: 1280, height: 720, frameRate: 30, maxBitrate: 1_500_000 },
  '1080p': { tier: '1080p', width: 1920, height: 1080, frameRate: 30, maxBitrate: 3_000_000 },
}

/** 由低到高的档位顺序（升 / 降档按这个顺序走一档）。 */
export const VIDEO_TIERS: VideoTier[] = ['360p', '720p', '1080p']

/** 默认偏好：自动（以 360P 为基线，按网络环境自适应升降档）。 */
export const DEFAULT_VIDEO_QUALITY: VideoQualityChoice = 'auto'
/** 自动模式的起始档位：默认 360P。 */
export const DEFAULT_AUTO_TIER: VideoTier = '360p'
/** 普通用户允许的最高档位。 */
export const USER_MAX_TIER: VideoTier = '720p'
/** 管理员 / 站长允许的最高档位。 */
export const ADMIN_MAX_TIER: VideoTier = '1080p'

/** 自动模式：连续多少次采样满足升级条件才升一档 */
export const AUTO_UP_STREAK = 2
/** 自动模式：降档后多久内不再考虑升级（毫秒） */
export const AUTO_DOWNGRADE_COOLDOWN_MS = 20_000

const STORAGE_KEY = 'mc_call_video_quality'

export function tierRank(tier: VideoTier): number {
  return VIDEO_TIERS.indexOf(tier)
}

/** 角色允许的最高档位：管理员 / 站长可到 1080P，普通用户到 720P。 */
export function maxTierFor(isAdmin: boolean): VideoTier {
  return isAdmin ? ADMIN_MAX_TIER : USER_MAX_TIER
}

/** 归一偏好值：未知值回退「自动」；非管理员选择 1080P 时降到 720P。 */
export function normalizeVideoQuality(value: unknown, isAdmin: boolean): VideoQualityChoice {
  const v = typeof value === 'string' ? value.trim().toLowerCase() : ''
  if (v === 'auto') return 'auto'
  if (v === '360p' || v === '720p') return v
  if (v === '1080p') return isAdmin ? '1080p' : USER_MAX_TIER
  return DEFAULT_VIDEO_QUALITY
}

/** 实际生效档位：自动模式取 autoTier，手动模式取所选档位，并受角色上限约束。 */
export function tierForChoice(choice: VideoQualityChoice, autoTier: VideoTier, isAdmin: boolean): VideoTier {
  const wanted: VideoTier = choice === 'auto' ? autoTier : choice
  const max = maxTierFor(isAdmin)
  return tierRank(wanted) > tierRank(max) ? max : wanted
}

/** 画质菜单里的可选档位：普通用户看不到 1080P。 */
export function qualityOptionsFor(isAdmin: boolean): VideoQualityChoice[] {
  return isAdmin ? ['auto', '360p', '720p', '1080p'] : ['auto', '360p', '720p']
}

/** 档位 → i18n key（菜单项 / 提示里的画质名，统一用 360P / 720P / 1080P）。 */
export function videoTierLabel(tier: VideoTier): string {
  return tier.toUpperCase()
}

/**
 * 采集约束：宽高 / 帧率都用 ideal（不用 exact），
 * 摄像头不支持该分辨率时浏览器自动回落最接近的可用档，不会抛 OverconstrainedError。
 */
export function videoConstraintsFor(tier: VideoTier): MediaTrackConstraints {
  const s = VIDEO_TIER_SPECS[tier]
  return {
    width: { ideal: s.width },
    height: { ideal: s.height },
    aspectRatio: { ideal: s.width / s.height },
    frameRate: { ideal: s.frameRate },
  }
}

/** 读取本地保存的画质偏好（localStorage 不可用时返回 null，由调用方回退默认自动）。 */
export function readStoredVideoQuality(): string | null {
  try {
    return typeof localStorage === 'undefined' ? null : localStorage.getItem(STORAGE_KEY)
  } catch {
    return null
  }
}

export function writeStoredVideoQuality(choice: VideoQualityChoice): void {
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(STORAGE_KEY, choice)
  } catch {
    /* localStorage 不可用时仅本次通话生效 */
  }
}

// ===== 网络环境采样与自动升降档 =====

export type QualityLimit = 'none' | 'bandwidth' | 'cpu' | 'other' | null

/** 一次网络采样（由 getStats 与 Network Information API 汇总）。 */
export interface QualitySample {
  /** 发送方向可用带宽估计（bps），拿不到为 null */
  availableOutgoingBitrate: number | null
  /** 候选对 RTT（毫秒），拿不到为 null */
  rttMs: number | null
  /** 发送方向丢包率（0-1），拿不到为 null */
  lossRate: number | null
  /** 编码器受限原因：bandwidth 说明上行已经顶满 */
  qualityLimit: QualityLimit
  /** navigator.connection.downlink（Mbps），作为拿不到 stats 带宽时的兜底估计 */
  downlinkMbps: number | null
}

/** 可采样对象：真实 RTCPeerConnection 或单测里的假实现（getStats 返回 RTCStatsReport）。 */
export interface QualityStatsSource {
  getStats(): Promise<unknown>
}

function num(v: unknown): number | null {
  return typeof v === 'number' && Number.isFinite(v) ? v : null
}

function readDownlinkMbps(): number | null {
  try {
    const nav = navigator as Navigator & { connection?: { downlink?: unknown } }
    const d = num(nav.connection?.downlink)
    return d !== null && d > 0 ? d : null
  } catch {
    return null
  }
}

/**
 * 从 RTCPeerConnection.getStats() 汇总一次网络采样：
 *   - candidate-pair.availableOutgoingBitrate / currentRoundTripTime（带宽与 RTT）
 *   - remote-inbound-rtp.fractionLost（对端 / SFU 反馈的丢包率）与 roundTripTime
 *   - outbound-rtp(video).qualityLimitationReason（上行是否被带宽 / CPU 卡住）
 * 全拿不到时返回全 null 的样本（自动模式会维持当前档位不动）。
 */
export async function sampleQuality(conn: QualityStatsSource): Promise<QualitySample> {
  const out: QualitySample = {
    availableOutgoingBitrate: null,
    rttMs: null,
    lossRate: null,
    qualityLimit: null,
    downlinkMbps: readDownlinkMbps(),
  }
  let report: unknown
  try {
    report = await conn.getStats()
  } catch {
    return out
  }
  let bestAvailable = 0
  let rttMs: number | null = null
  let fractionLost = 0
  let hasFractionLost = false
  let limit: QualityLimit = null
  const visit = (raw: unknown) => {
    if (typeof raw !== 'object' || raw === null) return
    const r = raw as Record<string, unknown>
    const type = typeof r.type === 'string' ? r.type : ''
    if (type === 'candidate-pair') {
      const avail = num(r.availableOutgoingBitrate)
      if (avail !== null && avail > bestAvailable) {
        bestAvailable = avail
        const rtt = num(r.currentRoundTripTime)
        if (rtt !== null) rttMs = rtt * 1000
      } else if (rttMs === null && (r.nominated === true || r.state === 'succeeded')) {
        const rtt = num(r.currentRoundTripTime)
        if (rtt !== null) rttMs = rtt * 1000
      }
    } else if (type === 'remote-inbound-rtp') {
      const fl = num(r.fractionLost)
      if (fl !== null && fl >= 0) {
        fractionLost = Math.max(fractionLost, fl)
        hasFractionLost = true
      }
      if (rttMs === null) {
        const rtt = num(r.roundTripTime)
        if (rtt !== null) rttMs = rtt * 1000
      }
    } else if (type === 'outbound-rtp') {
      const kind = typeof r.kind === 'string' ? r.kind : typeof r.mediaType === 'string' ? r.mediaType : ''
      if (kind && kind !== 'video') return
      const reason = typeof r.qualityLimitationReason === 'string' ? r.qualityLimitationReason : ''
      if (reason === 'bandwidth' || reason === 'cpu' || reason === 'other' || reason === 'none') limit = reason
    }
  }
  type ReportLike = { forEach?: (cb: (r: unknown) => void) => void } & Iterable<unknown>
  const rep = report as ReportLike | null | undefined
  if (rep && typeof rep.forEach === 'function') {
    // RTCStatsReport.forEach((report, id) => …)：直接拿到报告对象
    rep.forEach((r: unknown) => visit(r))
  } else if (rep && typeof rep[Symbol.iterator] === 'function') {
    for (const item of rep) visit(Array.isArray(item) ? item[1] : item)
  }
  out.availableOutgoingBitrate = bestAvailable > 0 ? bestAvailable : null
  out.rttMs = rttMs !== null && rttMs >= 0 ? rttMs : null
  out.lossRate = hasFractionLost ? Math.min(1, Math.max(0, fractionLost)) : null
  out.qualityLimit = limit
  return out
}

/** 估算可用上行带宽：优先 stats 的可用带宽，退而用 Network Information 的 downlink 折算。 */
export function capacityOf(sample: QualitySample): number | null {
  if (sample.availableOutgoingBitrate !== null && sample.availableOutgoingBitrate > 0) {
    return sample.availableOutgoingBitrate
  }
  if (sample.downlinkMbps !== null && sample.downlinkMbps > 0) {
    // downlink 单位是 Mbps → bps；按 60% 折算成保守的可用上行估计
    return sample.downlinkMbps * 1_000_000 * 0.6
  }
  return null
}

/** 当前档位是否已经明显撑不住：带宽受限 / 丢包高 / RTT 过高 / 可用带宽低于本档码率的 55%。 */
export function shouldDowngrade(tier: VideoTier, sample: QualitySample): boolean {
  if (tierRank(tier) <= 0) return false
  if (sample.qualityLimit === 'bandwidth') return true
  if (sample.lossRate !== null && sample.lossRate >= 0.1) return true
  if (sample.rttMs !== null && sample.rttMs >= 800) return true
  const cap = capacityOf(sample)
  if (cap !== null && cap < VIDEO_TIER_SPECS[tier].maxBitrate * 0.55) return true
  return false
}

/** 升到这个档位是否稳妥：可用带宽至少是目标码率上限的 1.5 倍，且丢包 / RTT / 编码器都健康。 */
export function canUpgradeTo(tier: VideoTier, sample: QualitySample): boolean {
  if (sample.qualityLimit === 'bandwidth' || sample.qualityLimit === 'cpu' || sample.qualityLimit === 'other') return false
  if (sample.lossRate !== null && sample.lossRate > 0.03) return false
  if (sample.rttMs !== null && sample.rttMs > 350) return false
  const cap = capacityOf(sample)
  if (cap === null) return false
  return cap >= VIDEO_TIER_SPECS[tier].maxBitrate * 1.5
}

export function nextHigherTier(current: VideoTier, isAdmin: boolean): VideoTier | null {
  const curRank = tierRank(current)
  const maxRank = tierRank(maxTierFor(isAdmin))
  if (curRank >= maxRank) return null
  return VIDEO_TIERS[curRank + 1] ?? null
}

export interface AutoQualityResult {
  tier: VideoTier
  direction: 'up' | 'down' | 'same'
}

/**
 * 自动画质控制器：带迟滞的档位状态机（按通话实例创建，挂断 / 切手动后 reset）。
 *
 * - 降档：单次采样判定拥塞即降一档，并进入 20 秒冷却期（期间不升级）；
 * - 升档：需连续 AUTO_UP_STREAK 次采样都满足目标档位条件才升一档；
 * - 其余情况保持当前档位。
 */
export class AutoQualityController {
  private streak = 0
  private cooldownUntil = 0

  reset(): void {
    this.streak = 0
    this.cooldownUntil = 0
  }

  update(current: VideoTier, sample: QualitySample, now: number, isAdmin: boolean): AutoQualityResult {
    const cur = tierForChoice('auto', current, isAdmin)
    if (shouldDowngrade(cur, sample)) {
      this.streak = 0
      const lower = VIDEO_TIERS[Math.max(0, tierRank(cur) - 1)]
      if (lower && tierRank(lower) < tierRank(cur)) {
        this.cooldownUntil = now + AUTO_DOWNGRADE_COOLDOWN_MS
        return { tier: lower, direction: 'down' }
      }
      return { tier: cur, direction: 'same' }
    }
    const higher = nextHigherTier(cur, isAdmin)
    if (higher && now >= this.cooldownUntil && canUpgradeTo(higher, sample)) {
      this.streak += 1
      if (this.streak >= AUTO_UP_STREAK) {
        this.streak = 0
        return { tier: higher, direction: 'up' }
      }
      return { tier: cur, direction: 'same' }
    }
    this.streak = 0
    return { tier: cur, direction: 'same' }
  }
}
