import { describe, expect, it } from 'vitest'
import {
  APPEARANCE_CACHE_KEY,
  BUILTIN_BACKGROUNDS,
  DEFAULT_APPEARANCE,
  effectiveAppearance,
  glassEnabled,
  lowEndDevice,
  normalizeAppearance,
  readAppearanceCache,
  writeAppearanceCache,
} from './appearance.ts'
import { backgroundImageUrl } from './backgroundBounds.ts'

class MemStorage {
  m = new Map<string, string>()
  getItem(k: string) {
    return this.m.get(k) ?? null
  }
  setItem(k: string, v: string) {
    this.m.set(k, v)
  }
  removeItem(k: string) {
    this.m.delete(k)
  }
}

describe('外观偏好（ADR-438）', () => {
  it('内置 6 张背景，id 唯一', () => {
    expect(BUILTIN_BACKGROUNDS.map((b) => b.id)).toEqual(['aurora', 'ridge', 'ripple', 'mist', 'prism', 'paper'])
  })
  it('normalizeAppearance：非法值回落到默认，数值夹在范围内', () => {
    expect(normalizeAppearance(null)).toBeNull()
    expect(normalizeAppearance('x')).toBeNull()
    expect(
      normalizeAppearance({
        background: 'builtin:ridge',
        blur: 99,
        dim: -3,
        reduceTransparency: 'yes',
        immersive: 'yes',
      }),
    ).toEqual({
      background: 'builtin:ridge',
      blur: 40,
      dim: 0,
    })
    expect(normalizeAppearance({ background: 'builtin:nope' })).toEqual({})
    expect(
      normalizeAppearance({
        background: 'custom',
        customVersion: 'abc123',
        reduceTransparency: true,
        immersive: true,
      }),
    ).toEqual({
      background: 'custom',
      customVersion: 'abc123',
      reduceTransparency: true,
      immersive: true,
    })
  })
  it('effectiveAppearance：默认清晰实底；本人/全站选了背景图视为开启沉浸外观；false 可强制实底', () => {
    expect(effectiveAppearance(undefined, undefined)).toEqual({ ...DEFAULT_APPEARANCE, source: 'default' })
    expect(DEFAULT_APPEARANCE.immersive).toBe(false)
    const site = { background: 'builtin:mist', blur: 0, dim: 10 }
    expect(effectiveAppearance(undefined, site)).toMatchObject({
      background: 'builtin:mist',
      dim: 10,
      immersive: true,
      source: 'site',
    })
    // 只设置了 "减少透明度" 的本人偏好仍沿用全站背景
    expect(effectiveAppearance({ reduceTransparency: true }, site)).toMatchObject({
      background: 'builtin:mist',
      reduceTransparency: true,
      immersive: true,
      source: 'site',
    })
    expect(effectiveAppearance({ background: 'plain' }, site)).toMatchObject({
      background: 'plain',
      immersive: false,
      source: 'me',
    })
    expect(effectiveAppearance({ background: 'custom', customVersion: 'a1b2c3d4' }, site)).toMatchObject({
      background: 'custom',
      customVersion: 'a1b2c3d4',
      immersive: true,
      source: 'me',
    })
    expect(effectiveAppearance({ immersive: true }, site)).toMatchObject({
      background: 'builtin:mist',
      immersive: true,
      source: 'site',
    })
    expect(effectiveAppearance({ immersive: true, background: 'plain' }, site)).toMatchObject({
      background: 'plain',
      immersive: true,
      source: 'me',
    })
    expect(effectiveAppearance({ immersive: false }, site)).toMatchObject({
      background: 'plain',
      immersive: false,
    })
  })
  it('背景图地址：内置为独立 SVG 文件（按需加载）；纯色与自定义没有地址', () => {
    expect(backgroundImageUrl('builtin:ridge', 'dark')).toBe('/backgrounds/ridge-dark.svg')
    expect(backgroundImageUrl('builtin:aurora', 'light')).toBe('/backgrounds/aurora-light.svg')
    expect(backgroundImageUrl('plain', 'light')).toBeUndefined()
    expect(backgroundImageUrl('custom', 'light')).toBeUndefined()
  })
})

describe('玻璃开关（沉浸开关、减少透明度与降级）', () => {
  const ok = { immersive: true, reduce: false, systemReduce: false, supported: true, lowEnd: false }
  it('全部满足时开启', () => expect(glassEnabled(ok)).toBe(true))
  it('未开启沉浸外观、本人选择减少透明度、系统要求、浏览器不支持、低性能设备时关闭', () => {
    expect(glassEnabled({ ...ok, immersive: false })).toBe(false)
    expect(glassEnabled({ ...ok, reduce: true })).toBe(false)
    expect(glassEnabled({ ...ok, systemReduce: true })).toBe(false)
    expect(glassEnabled({ ...ok, supported: false })).toBe(false)
    expect(glassEnabled({ ...ok, lowEnd: true })).toBe(false)
  })
  it('低性能：≤ 2 核、≤ 2 GB 内存或省流量模式', () => {
    expect(lowEndDevice({ hardwareConcurrency: 8 })).toBe(false)
    expect(lowEndDevice({ hardwareConcurrency: 2 })).toBe(true)
    expect(lowEndDevice({ hardwareConcurrency: 8, deviceMemory: 1 })).toBe(true)
    expect(lowEndDevice({ hardwareConcurrency: 8, connection: { saveData: true } })).toBe(true)
    expect(lowEndDevice({})).toBe(false)
  })
})

describe('本地缓存（避免首屏闪烁）', () => {
  it('读写往返；损坏或缺失时为空', () => {
    const s = new MemStorage()
    expect(readAppearanceCache(s)).toEqual({})
    writeAppearanceCache({ theme: 'dark', appearance: { background: 'builtin:paper' } }, s)
    expect(readAppearanceCache(s)).toEqual({ theme: 'dark', appearance: { background: 'builtin:paper' } })
    s.setItem(APPEARANCE_CACHE_KEY, '{oops')
    expect(readAppearanceCache(s)).toEqual({})
  })
  it('存储不可用时不报错', () => {
    const broken = {
      getItem: () => {
        throw new Error('denied')
      },
      setItem: () => {
        throw new Error('denied')
      },
    }
    expect(readAppearanceCache(broken)).toEqual({})
    expect(() => writeAppearanceCache({ theme: 'dark' }, broken)).not.toThrow()
  })
})
