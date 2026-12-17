import { ApiError, type ErrorCode } from '@zeokeel/api-client'
import type { SiteAppInfo } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import {
  isAppDeveloper,
  loginHref,
  mobileHref,
  recordTitle,
  safeReturnTo,
  siteDensity,
  siteRecentEntry,
  siteSider,
  siteStatus,
  splitTopMenu,
  switchableApps,
} from './logic.ts'

const err = (code: ErrorCode) => new ApiError(403, { code, message: code, retryable: false })

const info = (over: Partial<SiteAppInfo> = {}): SiteAppInfo => ({
  key: 'crm',
  title: '客户关系管理',
  env: 'prod',
  launched: true,
  branding: { title: '销售', primaryColor: '#3358D4', navLayout: 'sidebar', home: 'auto', density: 'comfortable' },
  ...over,
})

describe('siteStatus（第 12.12.1 节状态页）', () => {
  it('加载中与正常', () => {
    expect(siteStatus({ env: 'prod', loading: true })).toBe('loading')
    expect(siteStatus({ env: 'prod', app: info() })).toBe('ok')
  })
  it('未登录', () => {
    expect(siteStatus({ env: 'prod', error: err('unauthenticated') })).toBe('unauthenticated')
  })
  it('无权限与应用不存在分开提示（ADR-133）', () => {
    expect(siteStatus({ env: 'prod', error: err('forbidden') })).toBe('forbidden')
    expect(siteStatus({ env: 'prod', error: err('not_found') })).toBe('not_found')
  })
  it('测试版中不是测试成员', () => {
    expect(siteStatus({ env: 'test', error: err('forbidden') })).toBe('not_test_member')
  })
  it('测试版不存在：负责人 / 开发者看到 "测试版尚未创建"，其他人看到 "测试版不可用"（ADR-133、232）', () => {
    expect(siteStatus({ env: 'test', error: err('not_found'), develop: true })).toBe('test_missing')
    expect(siteStatus({ env: 'test', error: err('not_found'), develop: false })).toBe('test_not_found')
    expect(siteStatus({ env: 'test', error: err('not_found') })).toBe('test_not_found')
  })
  it('构建中：不是负责人 / 开发者看到 "尚未发布"；负责人 / 开发者与测试版正常（不按角色名判断）', () => {
    expect(siteStatus({ env: 'prod', app: info({ launched: false }), develop: false })).toBe('unlaunched')
    expect(siteStatus({ env: 'prod', app: info({ launched: false }) })).toBe('unlaunched')
    expect(siteStatus({ env: 'prod', app: info({ launched: false }), develop: true })).toBe('ok')
    expect(siteStatus({ env: 'test', app: info({ env: 'test', launched: false }) })).toBe('ok')
  })
  it('应用不可用与其他错误', () => {
    expect(siteStatus({ env: 'prod', error: err('unavailable') })).toBe('unavailable')
    expect(siteStatus({ env: 'prod', error: new Error('x') })).toBe('error')
  })
})

describe('isAppDeveloper（负责人或开发者，来自 platform.me.permissions.apps[].develop）', () => {
  it('develop 为真，或测试版中正以角色视角查看（只有负责人 / 开发者能切换视角）', () => {
    expect(isAppDeveloper(true)).toBe(true)
    expect(isAppDeveloper(false)).toBe(false)
    expect(isAppDeveloper(false, 'sales')).toBe(true)
    expect(isAppDeveloper(undefined)).toBe(false)
  })
})

describe('safeReturnTo（只接受站内路径）', () => {
  it.each([
    ['/a/crm/objects/deal?x=1', '/a/crm/objects/deal?x=1'],
    ['/t/crm', '/t/crm'],
    ['//evil.example.com', '/'],
    ['/\\evil.example.com', '/'],
    ['https://evil.example.com', '/'],
    ['javascript:alert(1)', '/'],
    ['crm', '/'],
    ['', '/'],
    [null, '/'],
  ])('%s → %s', (input, want) => {
    expect(safeReturnTo(input)).toBe(want)
  })
})

describe('loginHref', () => {
  it('带 returnTo 当前站点路径', () => {
    expect(loginHref('/a/crm/objects/deal', '?q=1')).toBe('/login?returnTo=%2Fa%2Fcrm%2Fobjects%2Fdeal%3Fq%3D1')
  })
})

describe('splitTopMenu（navLayout: top，超出部分收入 "更多"）', () => {
  it('不超过 7 项时全部显示', () => {
    const xs = [1, 2, 3, 4, 5, 6, 7]
    expect(splitTopMenu(xs)).toEqual({ visible: xs, more: [] })
  })
  it('超过 7 项时前 6 项显示，其余收入更多', () => {
    const xs = [1, 2, 3, 4, 5, 6, 7, 8, 9]
    expect(splitTopMenu(xs)).toEqual({ visible: [1, 2, 3, 4, 5, 6], more: [7, 8, 9] })
  })
})

describe('siteDensity（个人偏好优先）', () => {
  it('按偏好，否则按 branding', () => {
    expect(siteDensity('comfortable', 'compact')).toBe('compact')
    expect(siteDensity('compact', 'comfortable')).toBe('default')
    expect(siteDensity('compact', undefined)).toBe('compact')
    expect(siteDensity(undefined, undefined)).toBe('default')
  })
})

describe('switchableApps（切换应用）', () => {
  it('只列出其他可用的应用；可访问的应用 < 2 时为空', () => {
    const apps = [
      { key: 'crm', name: 'CRM', status: 'active' },
      { key: 'oa', name: 'OA', status: 'active' },
      { key: 'old', name: 'Old', status: 'disabled' },
    ]
    expect(switchableApps(apps, 'crm').map((a) => a.key)).toEqual(['oa'])
    expect(switchableApps(apps.slice(0, 1), 'crm')).toEqual([])
  })
  it('有 myAccess 时只列出有正式版访问权的应用', () => {
    const apps = [
      { key: 'crm', name: 'CRM', status: 'active', myAccess: { prod: true, test: true, admin: true } },
      { key: 'oa', name: 'OA', status: 'active', myAccess: { prod: false, test: false, admin: false } },
      { key: 'hr', name: 'HR', status: 'active', myAccess: { prod: true, test: false, admin: false } },
    ]
    expect(switchableApps(apps, 'crm').map((a) => a.key)).toEqual(['hr'])
  })
})

describe('siteRecentEntry', () => {
  it('站点首页与列表记为应用访问', () => {
    expect(siteRecentEntry('/a/crm', 'crm', 'prod', '销售管理')).toEqual({ app: 'crm', env: 'prod', title: '销售管理' })
    expect(siteRecentEntry('/t/crm/views/big', 'crm', 'test', '销售管理')).toEqual({
      app: 'crm',
      env: 'test',
      title: '销售管理',
    })
  })
  it('记录详情记为记录访问：标题为记录标题，未加载时为对象名（不显示记录 ID）', () => {
    const id = '01a26349-430e-7629-8343-91983366b875'
    expect(siteRecentEntry(`/a/crm/objects/deal/${id}`, 'crm', 'prod', '销售管理', { deal: '商机' })).toEqual({
      app: 'crm',
      env: 'prod',
      object: 'deal',
      id,
      title: '商机',
    })
    expect(
      siteRecentEntry(`/a/crm/objects/deal/${id}`, 'crm', 'prod', '销售管理', { deal: '商机' }, '华东大客户续约'),
    ).toEqual({ app: 'crm', env: 'prod', object: 'deal', id, title: '商机 · 华东大客户续约' })
  })
  it('recordTitle：取对象的标题字段，没有或为空时为 undefined', () => {
    expect(recordTitle({ name: '华东续约', id: 'x' }, 'name')).toBe('华东续约')
    expect(recordTitle({ no: 42 }, 'no')).toBe('42')
    expect(recordTitle({ name: '' }, 'name')).toBeUndefined()
    expect(recordTitle({ id: 'x' }, undefined)).toBeUndefined()
    expect(recordTitle(undefined, 'name')).toBeUndefined()
  })
  it('新建、编辑页与站外路径不记', () => {
    expect(siteRecentEntry('/a/crm/objects/deal/new', 'crm', 'prod', 'x')).toEqual({
      app: 'crm',
      env: 'prod',
      title: 'x',
    })
    expect(siteRecentEntry('/a/crm/objects/deal/42/edit', 'crm', 'prod', 'x')).toBeUndefined()
    expect(siteRecentEntry('/studio/crm', 'crm', 'prod', 'x')).toBeUndefined()
  })
})

describe('mobileHref（窄屏切换到手机版，第 12.6 节）', () => {
  it('同一路径加 /m 前缀，保留查询参数', () => {
    expect(mobileHref('/a/crm/objects/customer', '?view=mine')).toBe('/m/a/crm/objects/customer?view=mine')
    expect(mobileHref('/t/crm/')).toBe('/m/t/crm/')
  })
})

describe('siteSider（站点侧栏按宽度的布局，ADR-136）', () => {
  it('≥ 1200：展开，宽 232', () => {
    expect(siteSider(1440)).toEqual({ mode: 'expanded', width: 232 })
    expect(siteSider(1200)).toEqual({ mode: 'expanded', width: 232 })
  })
  it('992–1199（含 1024、1100 的笔记本缩放宽度）：仍展开，宽 200，不折叠成单字', () => {
    expect(siteSider(1199)).toEqual({ mode: 'expanded', width: 200 })
    expect(siteSider(1100)).toEqual({ mode: 'expanded', width: 200 })
    expect(siteSider(1024)).toEqual({ mode: 'expanded', width: 200 })
    expect(siteSider(992)).toEqual({ mode: 'expanded', width: 200 })
  })
  it('768–991：默认折叠为图标栏（悬停显示名称）', () => {
    expect(siteSider(991)).toEqual({ mode: 'collapsed', width: 200 })
    expect(siteSider(768)).toEqual({ mode: 'collapsed', width: 200 })
  })
  it('< 768：不显示侧栏，用抽屉', () => {
    expect(siteSider(767)).toEqual({ mode: 'drawer', width: 0 })
    expect(siteSider(375)).toEqual({ mode: 'drawer', width: 0 })
  })
})
