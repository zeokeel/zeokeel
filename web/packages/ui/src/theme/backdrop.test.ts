import { describe, expect, it } from 'vitest'
import { DEFAULT_APPEARANCE } from './appearance.ts'
import { backdropModel, imageScope } from './backdrop.ts'
import { GLASS } from './glass.ts'
import { darkTokens, tokens } from './tokens.ts'

const ap = (x: object) => ({ ...DEFAULT_APPEARANCE, source: 'me' as const, ...x })

describe('背景层（ADR-436）', () => {
  it('纯色：没有背景层', () => {
    expect(backdropModel(ap({ background: 'plain' }), tokens, undefined)).toBeNull()
  })
  it('内置：静态 SVG 地址，不模糊、不暗化；玻璃层级按该图的颜色界限计算', () => {
    const m = backdropModel(ap({ background: 'builtin:ridge', blur: 30, dim: 50 }), darkTokens, undefined)
    expect(m).toMatchObject({ url: 'url("/backgrounds/ridge-dark.svg")', blur: 0, dim: 0 })
    expect(m?.levels.shell).toBeGreaterThanOrEqual(GLASS.dark.floor.shell)
  })
  it('自定义：图片未到时不画（不闪一张错的图）；到了用本人的模糊、暗化，层级按亮度统计提高', () => {
    expect(backdropModel(ap({ background: 'custom' }), tokens, undefined)).toBeNull()
    const img = { dataUri: 'data:image/jpeg;base64,AAAA', stats: { min: 0.02, max: 0.9, mean: 0.4 } }
    const m = backdropModel(ap({ background: 'custom', blur: 20, dim: 30 }), tokens, img)
    expect(m).toMatchObject({ url: 'url("data:image/jpeg;base64,AAAA")', blur: 20, dim: 30 })
    expect(m?.levels.sheet).toBeGreaterThan(GLASS.light.floor.sheet)
  })
  it('自定义图片从本人或全站范围读取', () => {
    expect(imageScope(ap({ background: 'custom' }))).toBe('me')
    expect(imageScope({ ...ap({ background: 'custom' }), source: 'site' })).toBe('site')
    expect(imageScope(ap({ background: 'plain' }))).toBeUndefined()
  })
})
