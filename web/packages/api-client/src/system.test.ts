import { describe, expect, it } from 'vitest'
import { initiatorName, SYSTEM_USER_ID } from './index.ts'

describe('initiatorName（流程自动发起的审批，发起人是系统用户）', () => {
  const nameOf = (id: string | null | undefined) => (id === 'u1' ? '张三' : (id ?? ''))
  it('系统用户显示系统文案，其他用户按用户名', () => {
    expect(SYSTEM_USER_ID).toBe('00000000-0000-7000-8000-000000000001')
    expect(initiatorName(SYSTEM_USER_ID, nameOf, '系统（流程）')).toBe('系统（流程）')
    expect(initiatorName('u1', nameOf, '系统（流程）')).toBe('张三')
    expect(initiatorName(undefined, nameOf, '系统（流程）')).toBe('')
  })
})
