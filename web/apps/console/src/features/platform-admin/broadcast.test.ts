import { describe, expect, it } from 'vitest'
import { broadcastInput, broadcastProblem } from './broadcast.ts'

describe('平台公告（platform.notification.send，缺口 10，ADR-123）', () => {
  const base = { title: ' 周六系统维护 ', body: ' 22:00–24:00 暂停服务 ' }
  it('全员 / 部门 / 角色 / 指定人 → 对应入参，标题与正文去空白', () => {
    expect(broadcastInput({ ...base, scope: 'all' })).toEqual({
      toAll: true,
      title: '周六系统维护',
      body: '22:00–24:00 暂停服务',
    })
    expect(broadcastInput({ ...base, scope: 'departments', departments: ['d1', 'd2'] })).toMatchObject({
      toDepartments: ['d1', 'd2'],
    })
    expect(broadcastInput({ ...base, scope: 'role', roleApp: 'crm', roleName: 'finance' })).toMatchObject({
      toRole: 'crm/finance',
    })
    expect(broadcastInput({ ...base, scope: 'users', users: ['u1'] })).toMatchObject({ toUsers: ['u1'] })
  })

  it('正文为空不传；选择了打开的应用时带 link', () => {
    const out = broadcastInput({ title: 't', body: '  ', scope: 'all', linkApp: 'crm' })
    expect(out).toEqual({ toAll: true, title: 't', link: { app: 'crm' } })
  })

  it('检查：标题必填、各范围必须选择对象、指定人最多 100 个', () => {
    expect(broadcastProblem({ title: ' ', scope: 'all' })).toBe('title')
    expect(broadcastProblem({ title: 't', scope: 'departments', departments: [] })).toBe('target')
    expect(broadcastProblem({ title: 't', scope: 'role', roleApp: 'crm' })).toBe('target')
    expect(broadcastProblem({ title: 't', scope: 'users', users: [] })).toBe('target')
    expect(
      broadcastProblem({ title: 't', scope: 'users', users: Array.from({ length: 101 }, (_, i) => `u${i}`) }),
    ).toBe('tooMany')
    expect(broadcastProblem({ title: 't', scope: 'all' })).toBeUndefined()
  })
})
