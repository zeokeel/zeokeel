import type { AgentProfile } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { avatarFileError, canClearMemory, draftOf, memoryDayLabel, memoryTimeGroups, profilePatch } from './persona.ts'

const base: AgentProfile = {
  name: '',
  avatar: '',
  guidelines: '',
  guidelinesSet: false,
  memoryEnabled: true,
  effectiveName: '小舟',
  defaults: { name: '小舟', guidelines: '回答先给结论' },
  orgGuidelines: '',
  memory: { longTerm: 0, daily: 0 },
}

describe('助理设置（ADR-256）', () => {
  it('草稿：没写过守则时显示组织默认模板', () => {
    expect(draftOf(base)).toEqual({ name: '', avatar: '', guidelines: '回答先给结论', memoryEnabled: true })
    expect(draftOf({ ...base, guidelinesSet: true, guidelines: '金额用万元' }).guidelines).toBe('金额用万元')
  })

  it('只提交改过的项；默认模板未改不提交守则', () => {
    const d = draftOf(base)
    expect(profilePatch(base, d)).toEqual({})
    expect(profilePatch(base, { ...d, name: ' 阿福 ', memoryEnabled: false })).toEqual({
      name: '阿福',
      memoryEnabled: false,
    })
    expect(profilePatch(base, { ...d, guidelines: '回答先给结论\n金额用万元' })).toEqual({
      guidelines: '回答先给结论\n金额用万元',
    })
    expect(profilePatch(base, { ...d, avatar: 'preset:robot' })).toEqual({ avatar: 'preset:robot' })
    const mine = { ...base, guidelinesSet: true, guidelines: '金额用万元' }
    expect(profilePatch(mine, { ...draftOf(mine), guidelines: '' })).toEqual({ guidelines: '' })
  })

  it('头像文件：只接受 PNG/JPEG/WebP，原图 ≤ 10 MB', () => {
    expect(avatarFileError({ type: 'image/png', size: 1000 })).toBeUndefined()
    expect(avatarFileError({ type: 'image/webp', size: 1000 })).toBeUndefined()
    expect(avatarFileError({ type: 'image/gif', size: 1000 })).toBe('invalid')
    expect(avatarFileError({ type: 'image/jpeg', size: 11 * 1024 * 1024 })).toBe('tooLarge')
  })

  it('工作日志日期', () => {
    expect(memoryDayLabel('2026-12-15', new Date('2026-12-15T10:00:00+08:00'))).toBe('today')
    expect(memoryDayLabel('2026-12-14', new Date('2026-12-15T10:00:00+08:00'))).toBe('yesterday')
    expect(memoryDayLabel('2026-12-01', new Date('2026-12-15T10:00:00+08:00'))).toBe('2026-12-01')
  })
})

describe('记忆页分组与清除入口（ADR-345，B10）', () => {
  const now = new Date(2026, 11, 16, 15, 0, 0)
  const at = (d: number, h = 10) => new Date(2026, 11, d, h, 0, 0).toISOString()
  const item = (id: string, updatedAt: string) =>
    ({ id, kind: 'fact', content: id, source: 'user', createdAt: updatedAt, updatedAt }) as const

  it('按更新时间分为今天 / 最近 7 天 / 更早，空组省略、组内保持原顺序', () => {
    const groups = memoryTimeGroups([item('a', at(16)), item('b', at(14)), item('c', at(1)), item('d', at(16, 8))], now)
    expect(groups.map((g) => [g.key, g.items.map((i) => i.id)])).toEqual([
      ['today', ['a', 'd']],
      ['week', ['b']],
      ['earlier', ['c']],
    ])
    expect(memoryTimeGroups([], now)).toEqual([])
  })

  it('没有任何记忆时不提供"全部清除"', () => {
    expect(canClearMemory(undefined)).toBe(false)
    expect(canClearMemory({ longTerm: 0, daily: 0 })).toBe(false)
    expect(canClearMemory({ longTerm: 0, daily: 2 })).toBe(true)
  })
})
