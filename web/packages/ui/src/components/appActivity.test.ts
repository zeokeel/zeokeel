import { describe, expect, it } from 'vitest'
import { byRecentActivity, recentVisits } from './appActivity.ts'

const app = (key: string, extra: Record<string, unknown> = {}) => ({ key, ...extra })
const rec = (a: string, at: string) => ({ app: a, at })

describe('byRecentActivity：我的应用按最近使用排序（第 12.11.2 节，控制台与移动端共用）', () => {
  it('取最近访问与最近更新中较晚者倒序；新建的应用在最前；相同时按 key', () => {
    const apps = [
      app('aaa', { createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-02T00:00:00Z' }),
      app('bbb', { createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z' }),
      app('ccc', { createdAt: '2026-01-01T00:00:00Z' }),
      app('ddd', { createdAt: '2026-06-01T00:00:00Z', updatedAt: '2026-06-01T08:00:00+08:00' }),
      app('eee', { createdAt: '2026-01-01T00:00:00Z', launchedAt: '2026-03-01T00:00:00Z' }),
    ]
    const recent = [
      rec('bbb', '2026-05-01T00:00:00Z'),
      rec('zzz', '2026-12-01T00:00:00Z'),
      rec('aaa', '2025-01-01T00:00:00Z'),
    ]
    expect(byRecentActivity(apps, recent).map((a) => a.key)).toEqual(['ddd', 'bbb', 'eee', 'aaa', 'ccc'])
  })
  it('不修改原数组；没有时间信息时按 key；同一应用多条访问取最近的', () => {
    const apps = [app('b'), app('a')]
    expect(byRecentActivity(apps, []).map((a) => a.key)).toEqual(['a', 'b'])
    expect(apps.map((a) => a.key)).toEqual(['b', 'a'])
    const two = [app('x', { updatedAt: '2026-02-01T00:00:00Z' }), app('y', { updatedAt: '2026-03-01T00:00:00Z' })]
    expect(
      byRecentActivity(two, [rec('x', '2026-04-01T00:00:00Z'), rec('x', '2026-01-01T00:00:00Z')]).map((a) => a.key),
    ).toEqual(['x', 'y'])
  })
})

describe('recentVisits：从个人偏好 recent 取访问记录', () => {
  it('只保留 app 与 at 为字符串的项；非数组为空', () => {
    expect(recentVisits([{ app: 'a', at: 'z', env: 'prod' }, { app: 1 }, null, { app: 'b' }])).toEqual([
      { app: 'a', at: 'z' },
    ])
    expect(recentVisits(undefined)).toEqual([])
    expect(recentVisits({})).toEqual([])
  })
})
