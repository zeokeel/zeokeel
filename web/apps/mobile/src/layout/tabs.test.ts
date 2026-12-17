import { describe, expect, it } from 'vitest'
import { visibleTabs } from './TabLayout.tsx'

describe('底部标签（ADR-224）', () => {
  it('个人助理可用时 "助理" 排第一，其余顺序不变', () => {
    expect(visibleTabs(true).map((x) => x.key)).toEqual(['/assistant', '/', '/todo', '/notifications', '/me'])
  })
  it('不可用时没有 "助理"', () => {
    expect(visibleTabs(false).map((x) => x.key)).toEqual(['/', '/todo', '/notifications', '/me'])
  })
})
