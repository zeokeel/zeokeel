import { describe, expect, it } from 'vitest'
import { checkImageFile, fitWithin } from './prepareImage.ts'

describe('上传前的图片处理（ADR-437）', () => {
  it('长边缩到 2560 以内，不放大', () => {
    expect(fitWithin(5120, 2880, 2560)).toEqual({ width: 2560, height: 1440 })
    expect(fitWithin(1000, 3000, 2560)).toEqual({ width: 853, height: 2560 })
    expect(fitWithin(1600, 900, 2560)).toEqual({ width: 1600, height: 900 })
  })
  it('只接受图片、≤ 20 MB', () => {
    expect(checkImageFile({ type: 'image/webp', size: 1000 })).toBeUndefined()
    expect(checkImageFile({ type: 'application/pdf', size: 1000 })).toBe('type')
    expect(checkImageFile({ type: 'image/jpeg', size: 21 * 1024 * 1024 })).toBe('large')
  })
})
