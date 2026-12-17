import type { PlatformUser } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { SYSTEM_USER_ID, type UserForm, userActionBlocks, userCreateInput, userUpdatePatch } from './users.ts'

const user: PlatformUser = {
  id: 'u1',
  username: 'zhang',
  displayName: '张三',
  email: 'z@example.com',
  phone: null,
  status: 'active',
  locale: 'zh-CN',
  timezone: 'Asia/Shanghai',
  managerId: null,
  isService: false,
  departments: [{ id: 'd1', name: '销售', isPrimary: true, title: '经理' }],
  createdAt: '',
  updatedAt: '',
  lastLoginAt: null,
}

describe('用户表单 → 能力参数', () => {
  it('userUpdatePatch 只提交改动的字段；清空的可空字段提交 null', () => {
    const form: UserForm = {
      username: 'zhang',
      displayName: '张三',
      email: '',
      phone: '138',
      managerId: undefined,
      departmentIds: ['d1'],
      primaryDepartmentId: 'd1',
    }
    expect(userUpdatePatch(user, form)).toEqual({ id: 'u1', email: null, phone: '138' })
  })
  it('部门变化时整体替换并标注主部门，保留原职务', () => {
    const form: UserForm = {
      username: 'zhang',
      displayName: '张三',
      email: 'z@example.com',
      departmentIds: ['d1', 'd2'],
      primaryDepartmentId: 'd2',
    }
    expect(userUpdatePatch(user, form)).toEqual({
      id: 'u1',
      departments: [
        { id: 'd1', isPrimary: false, title: '经理' },
        { id: 'd2', isPrimary: true },
      ],
    })
  })
  it('没有改动时只有 id', () => {
    const form: UserForm = { username: 'zhang', displayName: '张三', email: 'z@example.com', departmentIds: ['d1'] }
    expect(userUpdatePatch(user, form)).toEqual({ id: 'u1' })
  })
  it('userCreateInput 省略空值', () => {
    expect(
      userCreateInput({ username: 'li', displayName: '李四', email: '', password: 'x', departmentIds: ['d1', 'd2'] }),
    ).toEqual({
      username: 'li',
      displayName: '李四',
      password: 'x',
      departments: [
        { id: 'd1', isPrimary: true },
        { id: 'd2', isPrimary: false },
      ],
    })
  })
})

describe('用户操作的限制', () => {
  const me = 'me-1'
  it('system 用户全部不可操作', () => {
    const b = userActionBlocks({ id: SYSTEM_USER_ID, username: 'system', isService: true }, me)
    expect(Object.keys(b).sort()).toEqual(['disable', 'edit', 'resetPassword', 'revokeSessions'])
  })
  it('不能停用、重置或强制退出自己，可以编辑', () => {
    const b = userActionBlocks({ id: me, username: 'admin', isService: false }, me)
    expect(b.disable).toBe('self')
    expect(b.resetPassword).toBe('selfPassword')
    expect(b.revokeSessions).toBe('selfSessions')
    expect(b.edit).toBeUndefined()
  })
  it('服务账号不能重置密码；其他用户不受限', () => {
    expect(userActionBlocks({ id: 'svc', username: 'bot', isService: true }, me)).toEqual({
      resetPassword: 'servicePassword',
    })
    expect(userActionBlocks({ id: 'u2', username: 'x', isService: false }, me)).toEqual({})
  })
})
