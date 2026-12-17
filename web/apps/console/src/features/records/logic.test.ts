import { describe, expect, it } from 'vitest'
import { groupNameMap, historyEntries, shareSubjectName } from './logic.ts'

describe('变更历史（第 7.9 节）', () => {
  it('historyEntries：后端 {actor_id, changes: {字段: [旧, 新]}} 转为列表', () => {
    expect(
      historyEntries({
        items: [
          {
            id: 'h1',
            at: 't',
            actor_id: 'u1',
            action: 'transition',
            transition: 'win',
            changes: { stage: ['a', 'b'] },
          },
        ],
      }),
    ).toEqual([
      {
        id: 'h1',
        at: 't',
        actorId: 'u1',
        action: 'transition',
        transition: 'win',
        changes: [{ field: 'stage', old: 'a', new: 'b' }],
      },
    ])
  })

  it('兼容 {by, changes: [{field, old, new}]}', () => {
    expect(
      historyEntries({
        items: [{ id: 'h2', at: 't', by: { id: 'u2' }, action: 'update', changes: [{ field: 'x', old: 1, new: 2 }] }],
      }),
    ).toEqual([{ id: 'h2', at: 't', actorId: 'u2', action: 'update', changes: [{ field: 'x', old: 1, new: 2 }] }])
  })
})

describe('共享对象的显示名', () => {
  const names = {
    user: (id: string) => `用户${id}`,
    department: (id: string) => `部门${id}`,
    group: (id: string) => `组${id}`,
  }
  it('按主体类型取名称', () => {
    expect(shareSubjectName({ subject_type: 'user', subject_id: 'u1' }, names)).toBe('用户u1')
    expect(shareSubjectName({ subject_type: 'department', subject_id: 'd1' }, names)).toBe('部门d1')
    expect(shareSubjectName({ subject_type: 'group', subject_id: 'g1' }, names)).toBe('组g1')
  })
  it('groupNameMap：platform.group.list 的项 → id → 名称', () => {
    expect(groupNameMap([{ id: 'g1', name: '销售' }]).get('g1')).toBe('销售')
  })
})

describe('关联区块新建（走查 G8）', () => {
  it('新建地址带关联字段；新建页从地址读出预填值', async () => {
    const { relatedCreatePath, prefillFromSearch } = await import('./logic.ts')
    expect(relatedCreatePath('/a/crm/objects/contact', 'customer', 'r 1')).toBe(
      '/a/crm/objects/contact/new?customer=r+1',
    )
    expect(prefillFromSearch(new URLSearchParams('customer=r1&x='))).toEqual({ customer: 'r1' })
    expect(prefillFromSearch(new URLSearchParams(''))).toBeUndefined()
  })
})
