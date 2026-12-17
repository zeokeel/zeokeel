import type { TodoItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { todoListArgs, todoRowTarget, usesTodoList } from './todoModel.ts'

const base: TodoItem = {
  id: 't1',
  source: 'approval',
  app: 'crm',
  appName: '客户管理',
  env: 'prod',
  system: null,
  refId: 'task-1',
  title: '大额商机审批',
  summary: null,
  link: { app: 'crm', object: 'approval', id: 'inst-1' },
  url: null,
  status: 'open',
  dueAt: null,
  delegatedFrom: null,
  createdAt: '2026-12-10T07:00:00Z',
  updatedAt: '2026-12-10T07:00:00Z',
  doneAt: null,
}

describe('移动端统一待办（ADR-092）', () => {
  it('我的待办与抄送我的用 platform.todo.list，其余页签仍按应用查审批实例', () => {
    expect(usesTodoList('tasks')).toBe(true)
    expect(usesTodoList('cc')).toBe(true)
    expect(usesTodoList('initiated')).toBe(false)
  })
  it('列表参数：抄送页签只取抄送；站点内只取本应用', () => {
    expect(todoListArgs('tasks', null, undefined)).toEqual({ limit: 20 })
    expect(todoListArgs('cc', 'crm', 'c2')).toEqual({ limit: 20, source: 'cc', app: 'crm', cursor: 'c2' })
  })
  it('审批与抄送打开移动端审批详情（测试版 /t/），外部待办在新窗口打开', () => {
    expect(todoRowTarget(base)).toEqual({ kind: 'internal', path: '/a/crm/approvals/inst-1' })
    expect(todoRowTarget({ ...base, source: 'cc', env: 'test' })).toEqual({
      kind: 'internal',
      path: '/t/crm/approvals/inst-1',
    })
    const ext = { ...base, source: 'external' as const, app: null, link: null, url: 'https://erp.example.com/1' }
    expect(todoRowTarget(ext)).toEqual({ kind: 'external', url: 'https://erp.example.com/1' })
    expect(todoRowTarget({ ...ext, url: 'ftp://x' })).toBeNull()
  })
})
