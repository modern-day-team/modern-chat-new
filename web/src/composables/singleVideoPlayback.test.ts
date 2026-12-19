// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { installSingleVideoPlayback } from './singleVideoPlayback'

describe('single video playback', () => {
  beforeEach(() => {
    document.body.innerHTML = '<video id="a"></video><video id="b"></video>'
    installSingleVideoPlayback()
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('pauses other playing videos when one starts', () => {
    const a = document.getElementById('a') as HTMLVideoElement
    const b = document.getElementById('b') as HTMLVideoElement
    const pauseA = vi.spyOn(a, 'pause').mockImplementation(() => {})
    const pauseB = vi.spyOn(b, 'pause').mockImplementation(() => {})

    Object.defineProperty(a, 'paused', { value: false, configurable: true })
    Object.defineProperty(b, 'paused', { value: false, configurable: true })

    b.dispatchEvent(new Event('play'))

    expect(pauseA).toHaveBeenCalledTimes(1)
    expect(pauseB).not.toHaveBeenCalled()
  })
})
