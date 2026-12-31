import { describe, expect, it } from 'vitest'
import { STUDIO_NAV, studioEntry, studioNavFor, studioNavGroups, studioSelected } from './studioNav.ts'

describe('构建工作室二级导航（第 12.11.3 节）', () => {
  it('十项，顺序与规格一致', () => {
    expect(STUDIO_NAV.map((n) => n.key)).toEqual([
      'overview',
      'build',
      'model',
      'flows',
      'pages',
      'roles',
      'test',
      'publish',
      'settings',
      'advanced',
    ])
  })
  it('导航分主组与手动编辑组：AI 优先，手工设计器收进折叠子菜单（ADR-555）', () => {
    const groups = studioNavGroups(STUDIO_NAV)
    expect(groups.primary.map((n) => n.key)).toEqual(['overview', 'build', 'test', 'publish'])
    expect(groups.manual.map((n) => n.key)).toEqual(['model', 'flows', 'pages', 'roles', 'settings', 'advanced'])
  })
  it.each([
    ['/studio/crm', 'overview'],
    ['/studio/crm/', 'overview'],
    ['/studio/crm/model/customer', 'model'],
    ['/studio/crm/versions/m1', 'publish'],
    ['/studio/crm/publish', 'publish'],
    ['/studio/crm/runs', 'flows'],
    ['/studio/crm/settings/secrets', 'settings'],
    ['/studio/crm/advanced/dsl', 'advanced'],
    ['/studio/crm/unknown', 'overview'],
  ])('%s → %s', (p, k) => {
    expect(studioSelected(p)).toBe(k)
  })
})

describe('工作室导航按应用权限过滤（第 12.11.3 节、ADR-229）', () => {
  it('负责人 / 开发者：完整十项，标题 "构建工作室"', () => {
    const v = studioNavFor({ develop: true, manage: true })
    expect(v.title).toBe('shell.studio')
    expect(v.items.map((n) => n.key)).toEqual(STUDIO_NAV.map((n) => n.key))
  })
  it('只有业务管理员：只见 "角色与成员" 与 "运行记录"，标题 "应用设置"', () => {
    const v = studioNavFor({ develop: false, manage: true })
    expect(v.title).toBe('shell.appSettings')
    expect(v.items.map((n) => [n.key, n.path, n.label])).toEqual([
      ['roles', 'roles', 'studioNav.members'],
      ['runs', 'runs', 'studioNav.runs'],
    ])
    expect(studioSelected('/studio/crm/runs', v.items)).toBe('runs')
    expect(studioSelected('/studio/crm/roles', v.items)).toBe('roles')
  })
  it('没有应用权限（或权限集未加载）：不显示任何项', () => {
    expect(studioNavFor(undefined).items).toEqual([])
    expect(studioNavFor({ develop: false, manage: false }).items).toEqual([])
  })
  it('应用设置入口：开发者进构建工作室，业务管理员进角色与成员', () => {
    expect(studioEntry('a b', { develop: true, manage: false })).toEqual({ to: '/studio/a%20b', kind: 'studio' })
    expect(studioEntry('crm', { develop: false, manage: true })).toEqual({ to: '/studio/crm/roles', kind: 'settings' })
    expect(studioEntry('crm', { develop: false, manage: false })).toBeUndefined()
    expect(studioEntry('crm', undefined)).toBeUndefined()
  })
})
