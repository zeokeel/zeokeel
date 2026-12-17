import { describe, expect, it } from 'vitest'
import { brand, brandCopy, brandIds, brandLogos } from './index.ts'

describe('@zeokeel/brand', () => {
  it('从构建期生成的品牌数据读取品牌事实与界面文案', () => {
    expect(brand.id).toBeTruthy()
    expect(brand.name).toBeTruthy()
    for (const locale of ['zh-CN', 'en-US'] as const) {
      expect(brandCopy[locale].product).toBe(brand.name)
      expect(brandCopy[locale].tagline).toBeTruthy()
      expect(brandCopy[locale].poweredBy).toContain(brand.name)
    }
  })

  it('技术标识由 id/name 派生', () => {
    expect(brandIds.id).toBe(brand.id)
    expect(brandIds.envHeader).toBe(`${brand.name}-Env`)
    expect(brandIds.actAsHeader).toBe(`${brand.name}-Act-As`)
    expect(brandIds.dslPrefix).toBe(`x-${brand.id}-`)
    expect(brandIds.bundleFormat('v1')).toBe(`${brand.id}.app-bundle/v1`)
    expect(brandIds.storageKey('a.b')).toBe(`${brand.id}.a.b`)
    expect(brandIds.signatureHeader).toBe(`X-${brand.name}-Signature`)
    expect(brandLogos).toEqual({ light: '/logo.svg', dark: '/logo-dark.svg', mark: '/logo-mark.svg' })
  })
})
