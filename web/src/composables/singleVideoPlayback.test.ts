// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { installSingleVideoPlayback } from './singleVideoPlayback'

describe('single video playback', () => {
  let a: HTMLVideoElement
  let b: HTMLVideoElement

  beforeEach(() => {
    a = document.createElement('video')
    b = document.createElement('video')
    a.id = 'a'
    b.id = 'b'
    document.body.append(a, b)
    installSingleVideoPlayback()
  })

  afterEach(() => {
    document.body.replaceChildren()
  })

  it('pauses other playing videos when one starts', () => {
    const pauseA = vi.spyOn(a, 'pause').mockImplementation(() => {})
    const pauseB = vi.spyOn(b, 'pause').mockImplementation(() => {})

    Object.defineProperty(a, 'paused', { value: false, configurable: true })
    Object.defineProperty(b, 'paused', { value: false, configurable: true })

    b.dispatchEvent(new Event('play'))

    expect(pauseA).toHaveBeenCalledTimes(1)
    expect(pauseB).not.toHaveBeenCalled()
  })

  it('does not pause call videos when a normal video starts', () => {
    const call = document.createElement('video')
    call.setAttribute('data-call-video', '')
    document.body.append(call)
    const pauseA = vi.spyOn(a, 'pause').mockImplementation(() => {})
    const pauseCall = vi.spyOn(call, 'pause').mockImplementation(() => {})

    Object.defineProperty(a, 'paused', { value: false, configurable: true })
    Object.defineProperty(call, 'paused', { value: false, configurable: true })

    b.dispatchEvent(new Event('play'))

    expect(pauseA).toHaveBeenCalledTimes(1)
    expect(pauseCall).not.toHaveBeenCalled()
  })

  it('a call video starting does not pause other videos', () => {
    const call = document.createElement('video')
    call.setAttribute('data-call-video', '')
    document.body.append(call)
    const pauseA = vi.spyOn(a, 'pause').mockImplementation(() => {})

    Object.defineProperty(a, 'paused', { value: false, configurable: true })

    call.dispatchEvent(new Event('play'))

    expect(pauseA).not.toHaveBeenCalled()
  })
})
