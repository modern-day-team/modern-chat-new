import { describe, expect, it } from 'vitest'

import { getPosterFrameSize } from './videoPoster'

describe('video poster frame sizing', () => {
  it('fits a wide source into the poster box without enlarging it', () => {
    expect(getPosterFrameSize(1920, 1080)).toEqual({ width: 640, height: 360 })
    expect(getPosterFrameSize(320, 180)).toEqual({ width: 320, height: 180 })
  })

  it('fits a tall source by height', () => {
    expect(getPosterFrameSize(1080, 1920)).toEqual({ width: 203, height: 360 })
  })

  it('ignores unavailable video dimensions', () => {
    expect(getPosterFrameSize(0, 0)).toBeNull()
    expect(getPosterFrameSize(Number.NaN, 1080)).toBeNull()
  })
})
