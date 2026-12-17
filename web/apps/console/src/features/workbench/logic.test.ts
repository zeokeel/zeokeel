import { type AppItemV2, normalizePermissions } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  appDisplayName,
  byRecentActivity,
  cardLinks,
  greetingKey,
  parseRecent,
  pushRecent,
  recentLabel,
  recentSubline,
  searchConsole,
  subtitleKey,
} from '../../shared/workbenchLogic.ts'

const app = (key: string, extra: Record<string, unknown> = {}) => ({
  key,
  name: key.toUpperCase(),
  status: 'active',
  ...extra,
})

describe('最近访问（个人偏好 recent）', () => {
  const e = (app: string, at: string, extra: Record<string, unknown> = {}) => ({
    app,
    env: 'prod',
    title: app,
    at,
    ...extra,
  })
  it('parseRecent 丢弃非法项并按时间倒序', () => {
    const r = parseRecent([
      e('a', '2026-01-01T00:00:00Z'),
      { app: 1 },
      'x',
      e('b', '2026-01-02T00:00:00Z'),
      e('c', 'x', { env: 'dev' }),
    ])
    expect(r.map((x) => x.app)).toEqual(['b', 'a'])
  })
  it('parseRecent 对非数组返回空', () => {
    expect(parseRecent(undefined)).toEqual([])
    expect(parseRecent({ a: 1 })).toEqual([])
  })
  it('pushRecent 去重（同应用、环境、对象、记录）、新的在前、最多 20 条', () => {
    const list = Array.from({ length: 20 }, (_, i) => e(`a${i}`, `2026-01-01T00:00:${String(i).padStart(2, '0')}Z`))
    const r = pushRecent(parseRecent(list), { app: 'a5', env: 'prod', title: 'A5', at: '2026-02-01T00:00:00Z' })
    expect(r).toHaveLength(20)
    expect(r[0]?.app).toBe('a5')
    expect(r.filter((x) => x.app === 'a5')).toHaveLength(1)
    const r2 = pushRecent(r, { app: 'new', env: 'test', title: 'N', at: '2026-03-01T00:00:00Z' })
    expect(r2).toHaveLength(20)
    expect(r2[0]?.app).toBe('new')
  })
})

describe('greetingKey', () => {
  it('按时段问候', () => {
    expect(greetingKey(6)).toBe('morning')
    expect(greetingKey(12)).toBe('noon')
    expect(greetingKey(15)).toBe('afternoon')
    expect(greetingKey(21)).toBe('evening')
    expect(greetingKey(2)).toBe('evening')
  })
})

describe('searchConsole：全局搜索（应用名、模板名，前端过滤）', () => {
  const apps = [app('crm', { name: '客户管理' }), app('oa', { name: '办公审批' })]
  const tps = [{ name: 'expense', title: '费用报销', summary: '报销审批', category: 'finance' }]
  it('按名称、key、模板标题与摘要匹配（不区分大小写）', () => {
    expect(searchConsole('客户', apps, tps).apps.map((a) => a.key)).toEqual(['crm'])
    expect(searchConsole('OA', apps, tps).apps.map((a) => a.key)).toEqual(['oa'])
    expect(searchConsole('审批', apps, tps).templates.map((t) => t.name)).toEqual(['expense'])
    expect(searchConsole('审批', apps, tps).apps.map((a) => a.key)).toEqual(['oa'])
  })
  it('按品牌标题（应用显示名）匹配', () => {
    const branded = [app('crm', { name: 'crm', branding: { title: '客户关系管理', primaryColor: '#000' } })]
    expect(searchConsole('客户', branded, []).apps.map((a) => a.key)).toEqual(['crm'])
  })
  it('appDisplayName 取应用名称；最近访问的应用条目也用应用名称（走查 L1）', () => {
    expect(appDisplayName({ name: '我的CRM' })).toBe('我的CRM')
    expect(recentLabel({ app: 'crm', title: '销售管理' }, { name: '我的CRM' })).toBe('我的CRM')
    expect(recentLabel({ app: 'crm', id: 'r1', title: '客户A' }, { name: '我的CRM' })).toBe('客户A')
    expect(recentLabel({ app: 'crm', object: 'customer', title: '客户' }, { name: '我的CRM' })).toBe('客户')
    expect(recentLabel({ app: 'gone', title: '旧' }, undefined)).toBe('旧')
  })
  it('最近访问的第二行：记录写所属应用名；应用条目本身不再重复应用名或标识', () => {
    expect(recentSubline({ app: 'crm', id: 'r1', title: '客户A' }, { name: '我的CRM' })).toBe('我的CRM')
    expect(recentSubline({ app: 'crm', title: '销售管理' }, { name: '我的CRM' })).toBeUndefined()
    expect(recentSubline({ app: 'gone', title: '旧' }, undefined)).toBeUndefined()
  })
  it('空查询不返回结果', () => {
    expect(searchConsole('  ', apps, tps)).toEqual({ apps: [], templates: [] })
  })
})

describe('byRecentActivity：我的应用按最近使用排序（第 12.11.2 节）', () => {
  const rec = (a: string, at: string) => ({ app: a, env: 'prod' as const, title: a, at })
  it('取最近访问与最近更新中较晚者倒序；新建的应用在最前；相同时按 key', () => {
    const apps = [
      app('aaa', { createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-02T00:00:00Z' }),
      app('bbb', { createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z' }),
      app('ccc', { createdAt: '2026-01-01T00:00:00Z' }),
      app('ddd', { createdAt: '2026-06-01T00:00:00Z', updatedAt: '2026-06-01T00:00:00Z' }),
      app('eee', { createdAt: '2026-01-01T00:00:00Z', launchedAt: '2026-03-01T00:00:00Z' }),
    ]
    const recent = [
      rec('bbb', '2026-05-01T00:00:00Z'),
      rec('zzz', '2026-12-01T00:00:00Z'),
      rec('aaa', '2025-01-01T00:00:00Z'),
    ]
    expect(byRecentActivity(apps, recent).map((a) => a.key)).toEqual(['ddd', 'bbb', 'eee', 'aaa', 'ccc'])
  })
  it('不修改原数组；没有时间信息时按 key', () => {
    const apps = [app('b'), app('a')]
    expect(byRecentActivity(apps, []).map((a) => a.key)).toEqual(['a', 'b'])
    expect(apps.map((a) => a.key)).toEqual(['b', 'a'])
  })
  it('同一应用多条访问记录取最近的一条（测试版访问也算）', () => {
    const apps = [app('x', { updatedAt: '2026-02-01T00:00:00Z' }), app('y', { updatedAt: '2026-03-01T00:00:00Z' })]
    const recent = [
      { app: 'x', env: 'test' as const, title: 'x', at: '2026-04-01T00:00:00Z' },
      rec('x', '2026-01-01T00:00:00Z'),
    ]
    expect(byRecentActivity(apps, recent).map((a) => a.key)).toEqual(['x', 'y'])
  })
})

describe('subtitleKey：工作台副标语随 AI 配置状态变化', () => {
  it('不能建应用的用户看门户说明', () => {
    expect(subtitleKey(false, true)).toBe('workbench.subtitlePortal')
  })
  it('AI 已配置或状态未知时显示许愿式副标语', () => {
    expect(subtitleKey(true, true)).toBe('workbench.subtitle')
    expect(subtitleKey(true, undefined)).toBe('workbench.subtitle')
  })
  it('AI 未配置时不承诺"交给内置 AI"', () => {
    expect(subtitleKey(true, false)).toBe('workbench.subtitleNoAi')
  })
})

describe('应用卡片入口（第 12.11.2 节，按 platform.me.permissions.apps[]，ADR-229、232）', () => {
  const a = (myAccess?: Record<string, boolean>) =>
    ({ key: 'crm', name: 'CRM', status: 'active', ...(myAccess ? { myAccess } : {}) }) as AppItemV2
  const perms = (apps: unknown[]) => normalizePermissions({ apps })
  it('终端用户只有 "打开"', () => {
    expect(cardLinks(a({ prod: true, test: false, admin: false }), perms([{ key: 'crm', use: true }]))).toEqual({
      openHref: '/a/crm',
    })
  })
  it('负责人 / 开发者另有 "构建"', () => {
    expect(cardLinks(a({ prod: true, test: true, admin: false }), perms([{ key: 'crm', develop: true }]))).toEqual({
      openHref: '/a/crm',
      buildHref: '/studio/crm',
    })
  })
  it('只有业务管理员另有 "应用设置"（进入角色与成员）', () => {
    expect(cardLinks(a({ prod: true, test: false, admin: false }), perms([{ key: 'crm', manage: true }]))).toEqual({
      openHref: '/a/crm',
      settingsHref: '/studio/crm/roles',
    })
  })
  it('权限集未列出该应用时回退到 myAccess 的 develop / manage（旧称 admin = 负责人）', () => {
    expect(cardLinks(a({ prod: true, test: true, admin: true }), undefined).buildHref).toBe('/studio/crm')
    expect(cardLinks(a({ prod: true, test: false, admin: false, manage: true }), undefined).settingsHref).toBe(
      '/studio/crm/roles',
    )
    // 不再因为是平台管理员就给 "构建"
    expect(cardLinks(a(), undefined)).toEqual({ openHref: '/a/crm' })
  })
})
