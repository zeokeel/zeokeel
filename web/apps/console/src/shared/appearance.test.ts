import { describe, expect, it } from 'vitest'
import { appearanceCacheOf, pickAppearanceSource } from './appearance.ts'

describe('外观来源（ADR-438）', () => {
  it('偏好未到达时用本地缓存（避免首屏闪烁）', () => {
    const r = pickAppearanceSource(undefined, undefined, {
      theme: 'dark',
      appearance: { background: 'builtin:ridge' },
    })
    expect(r.theme).toBe('dark')
    expect(r.appearance).toMatchObject({ background: 'builtin:ridge', source: 'me' })
  })
  it('偏好到达后以服务端为准，缓存不再起作用；本人没选背景时用全站默认', () => {
    const r = pickAppearanceSource(
      { theme: 'light' },
      { background: 'builtin:mist', blur: 0, dim: 0 },
      { theme: 'dark' },
    )
    expect(r.theme).toBe('light')
    expect(r.appearance).toMatchObject({ background: 'builtin:mist', source: 'site' })
  })
  it('写回缓存：只放明暗、本人外观与全站默认', () => {
    expect(appearanceCacheOf({ theme: 'dark', density: 'compact', appearance: { background: 'plain' } }, null)).toEqual(
      {
        theme: 'dark',
        appearance: { background: 'plain' },
      },
    )
    expect(appearanceCacheOf({}, { background: 'builtin:paper' })).toEqual({ site: { background: 'builtin:paper' } })
  })
})
