import { describe, expect, it } from 'vitest'
import type { ServerFrame } from '@/types/proto'
import {
  classifyMediaError, classifyRoute, classifyTransport, endedPresentation, formatDuration, isCallFrame,
  normalizeMediaType,
  safeParseJson, shouldHandleFrame,
  type FrameFilterContext,
} from './logic'

const ctx = (over: Partial<FrameFilterContext> = {}): FrameFilterContext => ({
  callId: 'c1', state: 'connecting', isCaller: false, selfId: 7, hasPeerConnection: true,
  ...over,
})

const frame = (type: string, extra: Record<string, unknown> = {}) =>
  ({ type, ...extra }) as unknown as ServerFrame

describe('isCallFrame', () => {
  it('只识别 call.* 帧', () => {
    expect(isCallFrame(frame('call.incoming'))).toBe(true)
    expect(isCallFrame(frame('message'))).toBe(false)
  })
})

describe('shouldHandleFrame', () => {
  it('来电：空闲且非自己发起才处理', () => {
    expect(shouldHandleFrame(frame('call.incoming', { fromUserId: 9 }), ctx({ state: 'idle', callId: '' }))).toBe(true)
    expect(shouldHandleFrame(frame('call.incoming', { fromUserId: 7 }), ctx({ state: 'idle', callId: '' }))).toBe(false)
    // 占线时仍返回 true：由 handleFrame 回绝来电（原行为）
    expect(shouldHandleFrame(frame('call.incoming', { fromUserId: 9 }), ctx({ state: 'active' }))).toBe(true)
  })

  it('非来电帧必须匹配当前 callId', () => {
    expect(shouldHandleFrame(frame('call.ended', { callId: 'c1' }), ctx())).toBe(true)
    expect(shouldHandleFrame(frame('call.ended', { callId: 'other' }), ctx())).toBe(false)
    expect(shouldHandleFrame(frame('call.ended', { callId: 'c1' }), ctx({ callId: '' }))).toBe(false)
  })

  it('accepted 只发主叫；offer 只发被叫且须 connecting 且已有 PC', () => {
    expect(shouldHandleFrame(frame('call.accepted', { callId: 'c1' }), ctx({ isCaller: true }))).toBe(true)
    expect(shouldHandleFrame(frame('call.accepted', { callId: 'c1' }), ctx({ isCaller: false }))).toBe(false)
    expect(shouldHandleFrame(frame('call.offer', { callId: 'c1' }), ctx())).toBe(true)
    expect(shouldHandleFrame(frame('call.offer', { callId: 'c1' }), ctx({ isCaller: true }))).toBe(false)
    expect(shouldHandleFrame(frame('call.offer', { callId: 'c1' }), ctx({ state: 'idle' }))).toBe(false)
    expect(shouldHandleFrame(frame('call.offer', { callId: 'c1' }), ctx({ hasPeerConnection: false }))).toBe(false)
  })

  it('answer 只发主叫；ice 需要 PC', () => {
    expect(shouldHandleFrame(frame('call.answer', { callId: 'c1' }), ctx({ isCaller: true }))).toBe(true)
    expect(shouldHandleFrame(frame('call.answer', { callId: 'c1' }), ctx())).toBe(false)
    expect(shouldHandleFrame(frame('call.ice', { callId: 'c1' }), ctx({ hasPeerConnection: false }))).toBe(false)
  })
})

describe('formatDuration / normalizeMediaType', () => {
  it('mm:ss 格式化', () => {
    expect(formatDuration(0)).toBe('00:00')
    expect(formatDuration(65)).toBe('01:05')
    expect(formatDuration(600)).toBe('10:00')
  })
  it('与消息列表共用同一实现：小数秒四舍五入、负数按 0 处理', () => {
    expect(formatDuration(59.6)).toBe('01:00')
    expect(formatDuration(-3)).toBe('00:00')
  })
  it('未知媒体类型归一为 audio', () => {
    expect(normalizeMediaType('video')).toBe('video')
    expect(normalizeMediaType('audio')).toBe('audio')
    expect(normalizeMediaType('evil')).toBe('audio')
    expect(normalizeMediaType(undefined)).toBe('audio')
  })
})

describe('safeParseJson', () => {
  it('合法 JSON 原样解析；坏包与空值返回 null（不抛异常）', () => {
    expect(safeParseJson<{ type: string }>('{"type":"offer"}')).toEqual({ type: 'offer' })
    expect(safeParseJson('not-json{')).toBe(null)
    expect(safeParseJson(undefined)).toBe(null)
    expect(safeParseJson('')).toBe(null)
  })
})

describe('endedPresentation', () => {
  it('挂断/断线：只展示结束面板，不弹错误提示（与主动挂断一致）', () => {
    expect(endedPresentation('hangup')).toEqual({ panel: true, toast: null })
    expect(endedPresentation('disconnect')).toEqual({ panel: true, toast: null })
  })
  it('accepted-elsewhere：只给专属提示，不进结束面板', () => {
    expect(endedPresentation('accepted-elsewhere')).toEqual({ panel: false, toast: 'call.accepted-elsewhere' })
  })
  it('其它原因：面板 + 具体提示；无 reason 时只给面板', () => {
    expect(endedPresentation('timeout')).toEqual({ panel: true, toast: 'call.timeout' })
    expect(endedPresentation('error')).toEqual({ panel: true, toast: 'call.error' })
    expect(endedPresentation(undefined)).toEqual({ panel: true, toast: null })
  })
})

describe('classifyMediaError', () => {
  const domErr = (name: string) => Object.assign(new Error(name), { name })

  it('权限被拒 / 策略拦截：提示去站点权限里重新允许', () => {
    expect(classifyMediaError(domErr('NotAllowedError'))).toBe('mediaErrDenied')
    expect(classifyMediaError(domErr('PermissionDeniedError'))).toBe('mediaErrDenied')
    expect(classifyMediaError(domErr('SecurityError'))).toBe('mediaErrDenied')
  })

  it('没有设备：与「被拒绝」区分开', () => {
    expect(classifyMediaError(domErr('NotFoundError'))).toBe('mediaErrNotFound')
    expect(classifyMediaError(domErr('DevicesNotFoundError'))).toBe('mediaErrNotFound')
    expect(classifyMediaError(domErr('OverconstrainedError'))).toBe('mediaErrNotFound')
  })

  it('设备被占用：提示关闭占用程序', () => {
    expect(classifyMediaError(domErr('NotReadableError'))).toBe('mediaErrBusy')
    expect(classifyMediaError(domErr('TrackStartError'))).toBe('mediaErrBusy')
    expect(classifyMediaError(domErr('AbortError'))).toBe('mediaErrBusy')
  })

  it('未知的 DOMException name：落到通用未知分支', () => {
    expect(classifyMediaError(domErr('WhateverError'))).toBe('mediaErrUnknown')
  })

  it('拿不到具体错误且运行环境没有 mediaDevices：提示浏览器不支持', () => {
    expect(classifyMediaError(null)).toBe('mediaErrUnsupported')
    expect(classifyMediaError(undefined)).toBe('mediaErrUnsupported')
  })
})

describe('classifyRoute', () => {
  it('两端都是 host 才是内网直连', () => {
    expect(classifyRoute('host', 'host')).toBe('lan')
  })

  it('任一端是 relay 即服务器中转', () => {
    expect(classifyRoute('relay', 'host')).toBe('relay')
    expect(classifyRoute('host', 'relay')).toBe('relay')
    expect(classifyRoute('relay', 'srflx')).toBe('relay')
  })

  it('其余组合是 P2P 直连', () => {
    expect(classifyRoute('srflx', 'srflx')).toBe('p2p')
    expect(classifyRoute('host', 'srflx')).toBe('p2p')
    expect(classifyRoute('prflx', 'srflx')).toBe('p2p')
  })

  it('未拿到候选类型时返回 null（调用方不显示）', () => {
    expect(classifyRoute(null, 'host')).toBe(null)
    expect(classifyRoute('host', undefined)).toBe(null)
    expect(classifyRoute('', 'host')).toBe(null)
  })
})

describe('classifyTransport', () => {
  const reports = [
    { id: 'T1', type: 'transport', selectedCandidatePairId: 'CP1' },
    { id: 'CP1', type: 'candidate-pair', localId: 'L1', remoteId: 'R1', nominated: true },
    { id: 'L1', type: 'local-candidate', candidateType: 'srflx', protocol: 'udp', port: 51234 },
    { id: 'R1', type: 'remote-candidate', candidateType: 'srflx' },
  ]

  it('直接传报告数组：推导出协议、端口与候选类型', () => {
    expect(classifyTransport(reports)).toEqual({
      protocol: 'udp', port: 51234, candidateType: 'srflx', relayKind: 'none',
    })
  })

  it('maplike 元组（浏览器 RTCStatsReport 的迭代形态）：同样能推导', () => {
    const maplike = reports.map((r) => [r.id, r] as [string, unknown])
    expect(classifyTransport(maplike)).toEqual({
      protocol: 'udp', port: 51234, candidateType: 'srflx', relayKind: 'none',
    })
  })

  it('relay 候选判为 TURN 中转', () => {
    const relayed = [
      { id: 'CP1', type: 'candidate-pair', localId: 'L1', remoteId: 'R1', state: 'succeeded' },
      { id: 'L1', type: 'local-candidate', candidateType: 'relay', protocol: 'tcp', port: 443 },
      { id: 'R1', type: 'remote-candidate', candidateType: 'host' },
    ]
    expect(classifyTransport(relayed)).toEqual({
      protocol: 'tcp', port: 443, candidateType: 'relay', relayKind: 'turn',
    })
  })

  it('没有选中候选对时返回 null（调用方不上报）', () => {
    expect(classifyTransport([])).toBe(null)
    expect(classifyTransport([{ id: 'T1', type: 'transport' }])).toBe(null)
    expect(classifyTransport([null, 'x', 42])).toBe(null)
  })
})
