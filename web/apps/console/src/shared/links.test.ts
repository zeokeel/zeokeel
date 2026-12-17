import { describe, expect, it } from 'vitest'
import { approvalsPath, notificationPath } from './links.ts'

describe('notificationPath（通知链接 → 路由，第 4.5.5 节）', () => {
  it('记录链接 → 详情页', () => {
    expect(notificationPath({ app: 'a1', object: 'o1', id: 'r/1' })).toBe('/a/a1/objects/o1/r%2F1')
  })
  it('只有对象 → 列表页；只有应用 → 应用首页', () => {
    expect(notificationPath({ app: 'a1', object: 'o1' })).toBe('/a/a1/objects/o1')
    expect(notificationPath({ app: 'a1' })).toBe('/a/a1')
  })
  it('审批通知（object = approval）→ 审批中心并打开实例', () => {
    expect(notificationPath({ app: 'a1', object: 'approval', id: 'i1' })).toBe('/a/a1/approvals?instance=i1')
  })
  it('测试版通知的链接指向 /t/<key>（第 12.12.3 节）', () => {
    expect(notificationPath({ app: 'a1', object: 'o1', id: 'r1' }, 'test')).toBe('/t/a1/objects/o1/r1')
    expect(notificationPath({ app: 'a1', object: 'approval', id: 'i1' }, 'test')).toBe('/t/a1/approvals?instance=i1')
    expect(approvalsPath('a1', undefined, 'test')).toBe('/t/a1/approvals')
  })
  it('无链接或结构不对时返回 undefined', () => {
    expect(notificationPath(null)).toBeUndefined()
    expect(notificationPath({ app: '' })).toBeUndefined()
    expect(notificationPath({ app: '../x' } as never)).toBeUndefined()
  })
})

describe('approvalsPath', () => {
  it('带或不带实例', () => {
    expect(approvalsPath('a1')).toBe('/a/a1/approvals')
    expect(approvalsPath('a1', 'i 1')).toBe('/a/a1/approvals?instance=i%201')
  })
})
