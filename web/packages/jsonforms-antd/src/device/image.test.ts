import { describe, expect, it } from 'vitest'
import { fitSize, JPEG_QUALITY, MAX_EDGE, watermarkLines } from './image.ts'

describe('照片压缩尺寸（ADR-098：长边 1920）', () => {
  it.each([
    [4000, 3000, 1920, 1440],
    [3000, 4000, 1440, 1920],
    [1920, 1080, 1920, 1080],
    [800, 600, 800, 600],
    [5000, 5000, 1920, 1920],
    [3001, 7, 1920, 4],
  ])('%i×%i → %i×%i', (w, h, ew, eh) => {
    expect(fitSize(w, h)).toEqual({ width: ew, height: eh })
  })
  it('常量', () => {
    expect(MAX_EDGE).toBe(1920)
    expect(JPEG_QUALITY).toBe(0.82)
  })
  it('非法尺寸返回至少 1 像素', () => {
    expect(fitSize(0, 0)).toEqual({ width: 1, height: 1 })
  })
})

describe('水印文本', () => {
  const at = new Date('2026-12-12T08:05:09Z')
  it('按 watermark 顺序生成：时间（本地时区）、用户、位置', () => {
    expect(
      watermarkLines(['time', 'user', 'location'], {
        at,
        timeZone: 'Asia/Shanghai',
        user: '张三',
        location: { lat: 31.230416, lng: 121.473701, accuracy: 12.4, at: at.toISOString(), source: 'gps' },
      }),
    ).toEqual(['2026-12-12 16:05:09', '张三', '31.23042, 121.47370 ±12m'])
  })
  it('缺少的项跳过；未知项忽略', () => {
    expect(watermarkLines(['user', 'location', 'weather' as never], { at, timeZone: 'UTC' })).toEqual([])
    expect(watermarkLines(['time'], { at, timeZone: 'UTC' })).toEqual(['2026-12-12 08:05:09'])
  })
})
