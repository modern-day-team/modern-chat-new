// @vitest-environment happy-dom

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { version as appVersion } from '../../package.json'
import { CLIENT_IDENTITY, clientRequestHeaders, detectClientType, getDeviceId } from './clientIdentity'

describe('detectClientType', () => {
  it('识别主流浏览器与系统', () => {
    const macChrome =
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36'
    expect(detectClientType(macChrome)).toBe('Chrome | macOS')

    const winEdge =
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36 Edg/126.0.0.0'
    expect(detectClientType(winEdge)).toBe('Edge | Windows')

    const linuxFirefox = 'Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0'
    expect(detectClientType(linuxFirefox)).toBe('Firefox | Linux')

    const iosSafari =
      'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1'
    expect(detectClientType(iosSafari)).toBe('Safari | iOS')

    const winOpera =
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36 OPR/112.0.0.0'
    expect(detectClientType(winOpera)).toBe('Opera | Windows')
  })

  it('空 UA 返回 browser，未知浏览器保留 Browser 标签', () => {
    expect(detectClientType('')).toBe('browser')
    expect(detectClientType('curl/8.0')).toBe('Browser')
  })
})

describe('getDeviceId', () => {
  beforeEach(() => localStorage.clear())
  afterEach(() => {
    vi.unstubAllGlobals()
    localStorage.clear()
  })

  it('首次生成并持久化，后续返回同一个值', () => {
    const first = getDeviceId()
    expect(first).not.toBe('')
    expect(localStorage.getItem('mc_device_id')).toBe(first)
    expect(getDeviceId()).toBe(first)
  })

  it('localStorage 不可用时退回空串且不抛错', () => {
    vi.stubGlobal('localStorage', {
      getItem: () => {
        throw new Error('denied')
      },
    })
    expect(getDeviceId()).toBe('')
  })
})

describe('CLIENT_IDENTITY / clientRequestHeaders', () => {
  beforeEach(() => localStorage.clear())
  afterEach(() => localStorage.clear())

  it('默认标识来自 package.json 版本', () => {
    expect(CLIENT_IDENTITY.platform).toBe('web')
    expect(CLIENT_IDENTITY.appVersion).toBe(appVersion)
    expect(CLIENT_IDENTITY.clientType).toBeTruthy()
  })

  it('请求头包含四项客户端标识', () => {
    const headers = clientRequestHeaders()
    expect(headers['X-Client-Platform']).toBe('web')
    expect(headers['X-Client-Type']).toBe(CLIENT_IDENTITY.clientType)
    expect(headers['X-Client-Version']).toBe(appVersion)
    expect(headers['X-Client-Device-ID']).toBe(getDeviceId())
  })

  it('可传入自定义 identity 覆盖请求头内容', () => {
    const headers = clientRequestHeaders({ platform: 'web', clientType: 'Test', appVersion: '9.9.9' })
    expect(headers['X-Client-Type']).toBe('Test')
    expect(headers['X-Client-Version']).toBe('9.9.9')
  })
})
