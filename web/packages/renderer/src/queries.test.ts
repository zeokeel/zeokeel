import type { OrgDepartment } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { lookupIds, shortId, userNameMap } from './queries.ts'

const dept = (id: string, members: Array<{ id: string; displayName: string }>): OrgDepartment =>
  ({
    id,
    parentId: null,
    name: id,
    code: null,
    leaderId: null,
    sort: 0,
    status: 'active',
    depth: 0,
    members: members.map((m) => ({ ...m, isPrimary: true })),
  }) as OrgDepartment

describe('用户显示名（共享查询的纯逻辑）', () => {
  it('userNameMap：从 platform.org.tree（含成员）收集 用户 ID → 显示名', () => {
    const m = userNameMap([
      dept('d1', [{ id: 'u1', displayName: '张三' }]),
      dept('d2', [
        { id: 'u1', displayName: '张三' },
        { id: 'u2', displayName: '李四' },
      ]),
    ])
    expect(m.get('u1')).toBe('张三')
    expect(m.get('u2')).toBe('李四')
    expect(m.size).toBe(2)
  })

  it('shortId 截取 ID 前 8 位', () => {
    expect(shortId('0193a1b2-aaaa-bbbb')).toBe('0193a1b2')
  })

  it('lookupIds：去重、去空、去掉已知用户，排序并最多 200 个', () => {
    const known = new Map([['u1', '张三']])
    expect(lookupIds(['u3', 'u1', null, undefined, '', 'u2', 'u3'], known)).toEqual(['u2', 'u3'])
    expect(
      lookupIds(
        Array.from({ length: 250 }, (_, i) => `x${i}`),
        known,
      ),
    ).toHaveLength(200)
  })
})
