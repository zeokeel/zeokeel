import { describe, expect, it } from 'vitest'
import {
  appPath,
  approvalPath,
  BASENAME,
  entryRedirect,
  expiredLoginPath,
  loginPath,
  notificationPath,
  objectPath,
  recordPath,
  siteReturnTo,
} from './paths.ts'

describe('entryRedirect', () => {
  it('站点根路径的确认页 /confirm/{id} 转到移动端路由', () => {
    expect(entryRedirect('/confirm/c_1-x', '')).toBe('/m/confirm/c_1-x')
  })
  it('直接打开 /m/index.html 时转到 /m/，保留查询串', () => {
    expect(entryRedirect('/m/index.html', '?a=1')).toBe('/m/?a=1')
  })
  it('/m 补全尾部斜杠', () => {
    expect(entryRedirect('/m', '')).toBe('/m/')
  })
  it('非法的确认 ID 与其他路径不处理', () => {
    expect(entryRedirect('/confirm/a/b', '')).toBeUndefined()
    expect(entryRedirect('/confirm/', '')).toBeUndefined()
  })
  it('旧地址 /m/apps/:app/* 转到 /m/a/:app/*（第 12.6 节），保留查询串', () => {
    expect(entryRedirect('/m/apps/crm', '')).toBe('/m/a/crm')
    expect(entryRedirect('/m/apps/crm/objects/deal/1', '?x=1')).toBe('/m/a/crm/objects/deal/1?x=1')
    expect(entryRedirect('/m/a/crm', '')).toBeUndefined()
  })
  it('basename 为 /m', () => {
    expect(BASENAME).toBe('/m')
  })
})

describe('loginPath', () => {
  it('带回跳地址；已在登录页时不带', () => {
    expect(loginPath('/apps/crm?x=1')).toBe('/login?next=%2Fapps%2Fcrm%3Fx%3D1')
    expect(loginPath('/login')).toBe('/login')
    expect(loginPath('/')).toBe('/login')
  })
})

describe('记录与审批路径', () => {
  it('编码路由参数', () => {
    expect(objectPath('crm', 'deal')).toBe('/a/crm/objects/deal')
    expect(recordPath('crm', 'deal', 'a/b')).toBe('/a/crm/objects/deal/a%2Fb')
    expect(approvalPath('crm', 'i1')).toBe('/a/crm/approvals/i1')
  })
  it('测试版站点以 /t/<key> 为前缀', () => {
    expect(appPath('crm', 'test')).toBe('/t/crm')
    expect(objectPath('crm', 'deal', 'test')).toBe('/t/crm/objects/deal')
    expect(recordPath('crm', 'deal', 'r1', 'test')).toBe('/t/crm/objects/deal/r1')
    expect(approvalPath('crm', 'i1', 'test')).toBe('/t/crm/approvals/i1')
    expect(notificationPath({ app: 'crm', object: 'deal', id: 'r1' }, 'test')).toBe('/t/crm/objects/deal/r1')
  })
})

describe('notificationPath', () => {
  it('审批通知打开审批详情', () => {
    expect(notificationPath({ app: 'crm', object: 'approval', id: 'i1' })).toBe('/a/crm/approvals/i1')
    expect(notificationPath({ app: 'crm', object: 'approval' })).toBe('/todo')
  })
  it('记录通知打开详情；只有对象时打开列表；只有应用时打开应用', () => {
    expect(notificationPath({ app: 'crm', object: 'deal', id: 'r1' })).toBe('/a/crm/objects/deal/r1')
    expect(notificationPath({ app: 'crm', object: 'deal' })).toBe('/a/crm/objects/deal')
    expect(notificationPath({ app: 'crm' })).toBe('/a/crm')
  })
  it('结构不合法时返回 undefined', () => {
    expect(notificationPath(null)).toBeUndefined()
    // 平台页面链接（ADR-245）：移动端只有对话、确认、待我处理；其余（管理端页面）不跳转
    expect(notificationPath({ page: 'assistant', conversation: 'c1', task: 't1' })).toBe('/assistant/c/c1?task=t1')
    expect(notificationPath({ page: 'todo' })).toBe('/todo')
    expect(notificationPath({ page: 'admin_billing', tab: 'budgets' })).toBeUndefined()
    expect(notificationPath({ app: '../x' })).toBeUndefined()
    expect(notificationPath({ app: 'crm', object: 'A b' })).toBeUndefined()
  })
  it('移动端没有任务详情页：只有任务的助理链接打开助理首页；工作区文件可在手机打开（ADR-428）', () => {
    expect(notificationPath({ page: 'assistant', task: 't1' })).toBe('/assistant')
    expect(notificationPath({ page: 'assistant' })).toBe('/assistant')
    expect(notificationPath({ page: 'assistant_files' })).toBe('/assistant/files')
    expect(notificationPath({ page: 'assistant_routines' })).toBeUndefined()
  })
})

describe('siteReturnTo', () => {
  it('登录后回到的站点路径（带 /m 前缀，供 OIDC returnTo 使用）', () => {
    expect(siteReturnTo('/apps/crm?x=1')).toBe('/m/apps/crm?x=1')
    expect(siteReturnTo(null)).toBe('/m/')
    expect(siteReturnTo('//evil')).toBe('/m/')
  })
})

describe('会话过期转登录页（不嵌套 next）', () => {
  it('路由位置带不带 /m 前缀都按路由内路径处理', () => {
    expect(expiredLoginPath('/a/crm', '?x=1')).toBe('/login?next=%2Fa%2Fcrm%3Fx%3D1')
    expect(expiredLoginPath('/m/a/crm', '?x=1')).toBe('/login?next=%2Fa%2Fcrm%3Fx%3D1')
    expect(expiredLoginPath('/m/', '')).toBe('/login')
    expect(expiredLoginPath('/m', '')).toBe('/login')
  })
  it('已经在登录页时不再跳转（否则 next 会一层层嵌套）', () => {
    expect(expiredLoginPath('/login', '?next=%2F')).toBeUndefined()
    expect(expiredLoginPath('/m/login', '?next=%2Fm%2F&admin=1')).toBeUndefined()
  })
  it('/mx 之类不是前缀', () => {
    expect(expiredLoginPath('/mx', '')).toBe('/login?next=%2Fmx')
  })
})
