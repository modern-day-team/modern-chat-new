import { describe, expect, it } from 'vitest'
import {
  ADMIN_MAX_TIER, AUTO_DOWNGRADE_COOLDOWN_MS, AUTO_UP_STREAK, AutoQualityController, DEFAULT_AUTO_TIER,
  DEFAULT_VIDEO_QUALITY, VIDEO_TIER_SPECS, canUpgradeTo, capacityOf, maxTierFor, nextHigherTier,
  normalizeVideoQuality, qualityOptionsFor, sampleQuality, shouldDowngrade, tierForChoice,
  videoConstraintsFor, videoTierLabel, type QualitySample,
} from './quality'

const healthy = (over: Partial<QualitySample> = {}): QualitySample => ({
  availableOutgoingBitrate: 6_000_000,
  rttMs: 60,
  lossRate: 0.005,
  qualityLimit: 'none',
  downlinkMbps: null,
  outboundVideoBitrate: null,
  inboundVideoBitrate: null,
  ...over,
})

describe('画质档位与权限', () => {
  it('默认偏好是自动、自动基线是 360P', () => {
    expect(DEFAULT_VIDEO_QUALITY).toBe('auto')
    expect(DEFAULT_AUTO_TIER).toBe('360p')
  })

  it('归一偏好值：未知回退自动，非管理员不能选 1080P', () => {
    expect(normalizeVideoQuality('auto', false)).toBe('auto')
    expect(normalizeVideoQuality('360P', false)).toBe('360p')
    expect(normalizeVideoQuality('720p', false)).toBe('720p')
    expect(normalizeVideoQuality('1080p', false)).toBe('720p')
    expect(normalizeVideoQuality('1080p', true)).toBe('1080p')
    expect(normalizeVideoQuality('4k', true)).toBe('auto')
    expect(normalizeVideoQuality(null, false)).toBe('auto')
    expect(normalizeVideoQuality(undefined, true)).toBe('auto')
  })

  it('实际生效档位：自动取 autoTier，手动取所选，并受角色上限约束', () => {
    expect(tierForChoice('auto', '360p', false)).toBe('360p')
    expect(tierForChoice('auto', '720p', false)).toBe('720p')
    expect(tierForChoice('auto', '1080p', false)).toBe('720p')
    expect(tierForChoice('auto', '1080p', true)).toBe('1080p')
    expect(tierForChoice('360p', '720p', true)).toBe('360p')
    expect(tierForChoice('720p', '360p', false)).toBe('720p')
    expect(tierForChoice('1080p', '360p', false)).toBe('720p')
    expect(tierForChoice('1080p', '360p', true)).toBe('1080p')
  })

  it('角色上限与菜单项：只有管理员 / 站长能看到 1080P', () => {
    expect(maxTierFor(false)).toBe('720p')
    expect(maxTierFor(true)).toBe(ADMIN_MAX_TIER)
    expect(qualityOptionsFor(false)).toEqual(['auto', '360p', '720p'])
    expect(qualityOptionsFor(true)).toEqual(['auto', '360p', '720p', '1080p'])
    expect(videoTierLabel('360p')).toBe('360P')
    expect(videoTierLabel('1080p')).toBe('1080P')
  })

  it('采集约束：按档位给出理想分辨率与帧率（ideal 而非 exact，避免设备不支持时报错）', () => {
    const c360 = videoConstraintsFor('360p')
    expect(c360.width).toEqual({ ideal: 640 })
    expect(c360.height).toEqual({ ideal: 360 })
    expect(c360.frameRate).toEqual({ ideal: 24 })
    const c720 = videoConstraintsFor('720p')
    expect(c720.width).toEqual({ ideal: 1280 })
    expect(c720.height).toEqual({ ideal: 720 })
    const c1080 = videoConstraintsFor('1080p')
    expect(c1080.width).toEqual({ ideal: 1920 })
    expect(c1080.height).toEqual({ ideal: 1080 })
    expect(VIDEO_TIER_SPECS['360p'].maxBitrate).toBeLessThan(VIDEO_TIER_SPECS['720p'].maxBitrate)
    expect(VIDEO_TIER_SPECS['720p'].maxBitrate).toBeLessThan(VIDEO_TIER_SPECS['1080p'].maxBitrate)
  })
})

describe('sampleQuality 网络采样', () => {
  const report = (entries: Record<string, unknown>[]) => ({
    forEach(cb: (r: unknown) => void) {
      for (const e of entries) cb(e)
    },
  })

  it('读取可用带宽 / RTT / 丢包 / 编码器受限原因（忽略音频出方向）', async () => {
    const fake = {
      getStats: async () =>
        report([
          { id: 'cp1', type: 'candidate-pair', state: 'succeeded', nominated: true, availableOutgoingBitrate: 2_400_000, currentRoundTripTime: 0.08 },
          { id: 'ri1', type: 'remote-inbound-rtp', kind: 'video', fractionLost: 0.02, roundTripTime: 0.09 },
          { id: 'ao1', type: 'outbound-rtp', kind: 'audio', qualityLimitationReason: 'bandwidth' },
          { id: 'vo1', type: 'outbound-rtp', kind: 'video', qualityLimitationReason: 'none' },
        ]),
    }
    const s = await sampleQuality(fake)
    expect(s.availableOutgoingBitrate).toBe(2_400_000)
    expect(s.rttMs).toBeCloseTo(80, 3)
    expect(s.lossRate).toBeCloseTo(0.02, 6)
    expect(s.qualityLimit).toBe('none')
  })

  it('带宽受限与丢包会被如实带出', async () => {
    const fake = {
      getStats: async () =>
        report([
          { id: 'cp1', type: 'candidate-pair', state: 'succeeded', availableOutgoingBitrate: 300_000, currentRoundTripTime: 0.4 },
          { id: 'ri1', type: 'remote-inbound-rtp', kind: 'video', fractionLost: 0.15 },
          { id: 'vo1', type: 'outbound-rtp', kind: 'video', qualityLimitationReason: 'bandwidth' },
        ]),
    }
    const s = await sampleQuality(fake)
    expect(s.qualityLimit).toBe('bandwidth')
    expect(s.lossRate).toBeCloseTo(0.15, 6)
    expect(s.rttMs).toBeCloseTo(400, 3)
  })

  it('getStats 抛错时返回空采样，不向外抛异常', async () => {
    const s = await sampleQuality({ getStats: async () => { throw new Error('closed') } })
    expect(s.availableOutgoingBitrate).toBeNull()
    expect(s.qualityLimit).toBeNull()
    expect(s.lossRate).toBeNull()
  })
})

describe('自动画质判定', () => {
  it('容量估计优先 stats 带宽，其次用 downlink 折算', () => {
    expect(capacityOf(healthy({ availableOutgoingBitrate: 1_234_000, downlinkMbps: 100 }))).toBe(1_234_000)
    expect(capacityOf(healthy({ availableOutgoingBitrate: null, downlinkMbps: 10 }))).toBe(6000 * 1000)
    expect(capacityOf(healthy({ availableOutgoingBitrate: null, downlinkMbps: null }))).toBeNull()
  })

  it('降档条件：带宽受限 / 丢包≥10% / RTT≥800ms / 带宽不足本档码率 55%', () => {
    expect(shouldDowngrade('720p', healthy({ qualityLimit: 'bandwidth' }))).toBe(true)
    expect(shouldDowngrade('720p', healthy({ lossRate: 0.12 }))).toBe(true)
    expect(shouldDowngrade('720p', healthy({ rttMs: 900 }))).toBe(true)
    expect(shouldDowngrade('720p', healthy({ availableOutgoingBitrate: 800_000 }))).toBe(true)
    // 360P 已是最低档，不再降
    expect(shouldDowngrade('360p', healthy({ qualityLimit: 'bandwidth' }))).toBe(false)
    expect(shouldDowngrade('720p', healthy())).toBe(false)
  })

  it('升档条件：带宽至少是目标档码率的 1.25 倍，且丢包 / RTT / 编码器健康', () => {
    // 720P 上限 1.5Mbps → 需要 ≥ 1.875Mbps
    expect(canUpgradeTo('720p', healthy({ availableOutgoingBitrate: 1_800_000 }))).toBe(false)
    expect(canUpgradeTo('720p', healthy({ availableOutgoingBitrate: 1_900_000 }))).toBe(true)
    expect(canUpgradeTo('720p', healthy({ qualityLimit: 'cpu' }))).toBe(false)
    expect(canUpgradeTo('720p', healthy({ lossRate: 0.05 }))).toBe(false)
    expect(canUpgradeTo('720p', healthy({ rttMs: 500 }))).toBe(false)
    expect(canUpgradeTo('720p', healthy({ availableOutgoingBitrate: null, downlinkMbps: null }))).toBe(false)
    // 1080P 上限 3Mbps → 需要 ≥ 3.75Mbps
    expect(canUpgradeTo('1080p', healthy({ availableOutgoingBitrate: 3_700_000 }))).toBe(false)
    expect(canUpgradeTo('1080p', healthy({ availableOutgoingBitrate: 3_800_000 }))).toBe(true)
  })

  it('拿不到带宽估计时：当前档位已跑满（≥ 上限 75%）且无受限也允许试探升一档', () => {
    const noCap = healthy({ availableOutgoingBitrate: null, downlinkMbps: null })
    // 当前 360P 上限 800kbps：实际发送 650kbps（81%）→ 可以试探升到 720P
    expect(canUpgradeTo('720p', { ...noCap, outboundVideoBitrate: 650_000 }, '360p')).toBe(true)
    // 只发了 200kbps（25%）：链路还没跑满当前档位，不升
    expect(canUpgradeTo('720p', { ...noCap, outboundVideoBitrate: 200_000 }, '360p')).toBe(false)
    // 没有当前档位 / 没有实际码率（首次采样）时不升
    expect(canUpgradeTo('720p', { ...noCap, outboundVideoBitrate: 650_000 })).toBe(false)
    expect(canUpgradeTo('720p', noCap, '360p')).toBe(false)
    // 即使跑满，编码器受限 / 丢包 / RTT 差也不升
    expect(canUpgradeTo('720p', { ...noCap, outboundVideoBitrate: 650_000, qualityLimit: 'bandwidth' }, '360p')).toBe(false)
    expect(canUpgradeTo('720p', { ...noCap, outboundVideoBitrate: 650_000, lossRate: 0.05 }, '360p')).toBe(false)
  })

  it('防御：目标档位必须严格高于当前档位（同档 / 降档直接拒绝）', () => {
    const s = healthy()
    expect(canUpgradeTo('720p', s, '720p')).toBe(false)
    expect(canUpgradeTo('360p', s, '720p')).toBe(false)
    expect(canUpgradeTo('1080p', s, '1080p')).toBe(false)
    expect(canUpgradeTo('1080p', s, '720p')).toBe(true)
    // 无带宽估计时同样受该防御约束
    const noCap = healthy({ availableOutgoingBitrate: null, downlinkMbps: null, outboundVideoBitrate: 450_000 })
    expect(canUpgradeTo('720p', noCap, '720p')).toBe(false)
  })

  it('下一档受角色上限约束：普通用户 720P 封顶，管理员可到 1080P', () => {
    expect(nextHigherTier('360p', false)).toBe('720p')
    expect(nextHigherTier('720p', false)).toBeNull()
    expect(nextHigherTier('720p', true)).toBe('1080p')
    expect(nextHigherTier('1080p', true)).toBeNull()
  })
})

describe('AutoQualityController 自动升降档状态机', () => {
  it('默认从 360P 起步，连续达标 2 次才升到 720P', () => {
    const ctrl = new AutoQualityController()
    const s = healthy()
    const r1 = ctrl.update('360p', s, 1000, false)
    expect(r1).toEqual({ tier: '360p', direction: 'same' })
    const r2 = ctrl.update('360p', s, 2000, false)
    expect(r2).toEqual({ tier: '720p', direction: 'up' })
    expect(AUTO_UP_STREAK).toBe(2)
  })

  it('普通用户封顶 720P：网络再好也不会自动升到 1080P', () => {
    const ctrl = new AutoQualityController()
    for (let i = 0; i < 6; i += 1) ctrl.update('720p', healthy({ availableOutgoingBitrate: 20_000_000 }), i * 1000, false)
    expect(ctrl.update('720p', healthy({ availableOutgoingBitrate: 20_000_000 }), 9000, false)).toEqual({
      tier: '720p', direction: 'same',
    })
  })

  it('管理员网络极好时可自动升到 1080P', () => {
    const ctrl = new AutoQualityController()
    const s = healthy({ availableOutgoingBitrate: 8_000_000 })
    expect(ctrl.update('720p', s, 1000, true).tier).toBe('720p')
    expect(ctrl.update('720p', s, 2000, true)).toEqual({ tier: '1080p', direction: 'up' })
  })

  it('一旦带宽受限立即降一档，并进入冷却期（20 秒内不升级）', () => {
    const ctrl = new AutoQualityController()
    const now = 10_000
    const down = ctrl.update('720p', healthy({ qualityLimit: 'bandwidth' }), now, false)
    expect(down).toEqual({ tier: '360p', direction: 'down' })
    // 冷却期内即使网络恢复也不升级
    expect(ctrl.update('360p', healthy(), now + 1000, false).tier).toBe('360p')
    expect(ctrl.update('360p', healthy(), now + 2000, false).tier).toBe('360p')
    // 冷却期结束后连续 2 次达标才升档
    const after = now + AUTO_DOWNGRADE_COOLDOWN_MS + 1
    expect(ctrl.update('360p', healthy(), after, false).tier).toBe('360p')
    expect(ctrl.update('360p', healthy(), after + 4000, false)).toEqual({ tier: '720p', direction: 'up' })
  })

  it('丢包或 RTT 过高会降档；轻度丢包只阻止升级', () => {
    const ctrl = new AutoQualityController()
    expect(ctrl.update('720p', healthy({ lossRate: 0.15 }), 1, false)).toEqual({ tier: '360p', direction: 'down' })
    ctrl.reset()
    expect(ctrl.update('720p', healthy({ rttMs: 900 }), 1, false)).toEqual({ tier: '360p', direction: 'down' })
    ctrl.reset()
    const mild = healthy({ lossRate: 0.05 })
    expect(ctrl.update('360p', mild, 1, false).direction).toBe('same')
    expect(ctrl.update('360p', mild, 9000, false).direction).toBe('same')
  })

  it('拿不到网络统计（全 null）时保持当前档位不动', () => {
    const ctrl = new AutoQualityController()
    const empty = healthy({ availableOutgoingBitrate: null, rttMs: null, lossRate: null, qualityLimit: null, downlinkMbps: null })
    // 注：outboundVideoBitrate 为 null 时没有「已跑满」信号，因此保持原档位
    for (let i = 0; i < 4; i += 1) {
      expect(ctrl.update('360p', empty, i * 4000, false)).toEqual({ tier: '360p', direction: 'same' })
    }
    expect(ctrl.update('720p', empty, 99_000, true)).toEqual({ tier: '720p', direction: 'same' })
  })

  it('只有 downlink 可用时也能作为升级依据（Firefox 等无 availableOutgoingBitrate 的浏览器）', () => {
    const ctrl = new AutoQualityController()
    const s = healthy({ availableOutgoingBitrate: null, downlinkMbps: 10 })
    expect(capacityOf(s)).toBe(6_000_000)
    expect(ctrl.update('360p', s, 1000, false).tier).toBe('360p')
    expect(ctrl.update('360p', s, 2000, false)).toEqual({ tier: '720p', direction: 'up' })
  })

  it('reset 清空迟滞与冷却：下一通电话从 360P 重新开始', () => {
    const ctrl = new AutoQualityController()
    ctrl.update('720p', healthy({ qualityLimit: 'bandwidth' }), 1000, false)
    ctrl.reset()
    expect(ctrl.update('360p', healthy(), 1500, false).tier).toBe('360p')
    expect(ctrl.update('360p', healthy(), 2000, false).tier).toBe('720p')
  })
})

describe('sampleQuality 实际收发码率（无带宽反馈时的兜底信号）', () => {
  const report = (entries: Record<string, unknown>[]) => ({
    forEach(cb: (r: unknown) => void) {
      for (const e of entries) cb(e)
    },
  })

  it('两次采样差分得出实际发送/接收视频码率与接收丢包率', async () => {
    const conn = { bytesSent: 100_000, bytesReceived: 50_000, lost: 0, recv: 100 }
    const fake = {
      getStats: async () =>
        report([
          { id: 'cp1', type: 'candidate-pair', state: 'succeeded', currentRoundTripTime: 0.05 },
          { id: 'vo1', type: 'outbound-rtp', kind: 'video', bytesSent: conn.bytesSent, qualityLimitationReason: 'none' },
          { id: 'vi1', type: 'inbound-rtp', kind: 'video', bytesReceived: conn.bytesReceived, packetsLost: conn.lost, packetsReceived: conn.recv },
        ]),
    }
    const first = await sampleQuality(fake)
    // 首次采样没有上一帧可差分
    expect(first.outboundVideoBitrate).toBeNull()
    expect(first.inboundVideoBitrate).toBeNull()
    expect(first.lossRate).toBeNull()

    conn.bytesSent += 250_000
    conn.bytesReceived += 100_000
    conn.lost += 5
    conn.recv += 195
    await new Promise((resolve) => setTimeout(resolve, 10))
    const second = await sampleQuality(fake)
    expect(second.outboundVideoBitrate).toBeGreaterThan(0)
    expect(second.inboundVideoBitrate).toBeGreaterThan(0)
    expect(second.lossRate).toBeCloseTo(5 / 200, 6)
    // 没有可用带宽估计时返回 null，由控制器走「已跑满」兜底
    expect(second.availableOutgoingBitrate).toBeNull()
  })
})
