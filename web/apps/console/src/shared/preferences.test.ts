import { describe, expect, it } from 'vitest'
import { normalizePreferences } from './preferences.ts'

describe('normalizePreferences（platform.ui.preferences 的值）', () => {
  it('丢弃非法值，保留未知键', () => {
    expect(
      normalizePreferences({ theme: 'dark', locale: 'fr', pageSize: 500, density: 'compact', colWidths: { a: 1 } }),
    ).toEqual({
      theme: 'dark',
      density: 'compact',
      colWidths: { a: 1 },
    })
  })

  it('非对象为空偏好', () => {
    expect(normalizePreferences(null)).toEqual({})
    expect(normalizePreferences('x')).toEqual({})
  })

  it('pageSize 只接受 10–200 的整数', () => {
    expect(normalizePreferences({ pageSize: 50 })).toEqual({ pageSize: 50 })
    expect(normalizePreferences({ pageSize: 5 })).toEqual({})
  })
})

describe('defaultHome', () => {
  it('只接受 auto / assistant / workbench，其他值丢弃', () => {
    expect(normalizePreferences({ defaultHome: 'assistant' })).toEqual({ defaultHome: 'assistant' })
    expect(normalizePreferences({ defaultHome: 'x' })).toEqual({})
  })
})
