import { describe, expect, it } from 'vitest'
import { LEGACY_ADMIN_PATHS } from './adminPaths.ts'
import { legacyAdminTarget } from './legacyRedirect.ts'
import { modelsHome, modelsTabOf, modelsTabs } from './modelsTabs.ts'

describe('旧地址跳转（ADR-421：旧书签不失效）', () => {
  it('身份源、企业应用 → 登录方式；AI 模型、计费、部门用量 → 模型与计费下的页签', () => {
    expect(LEGACY_ADMIN_PATHS).toEqual({
      'admin/idp': '/admin/login-methods',
      'admin/integrations/apps': '/admin/login-methods',
      'admin/enterprise-apps': '/admin/login-methods',
      'admin/ai': '/admin/models',
      'admin/billing': '/admin/models/billing',
      'admin/usage': '/admin/models/usage',
    })
  })
  it('按当前路径找新地址，保留查询参数与锚点（如 ?tab=prices&model=、?dept=）', () => {
    expect(legacyAdminTarget('/admin/billing', '?tab=prices&model=gpt', '')).toBe(
      '/admin/models/billing?tab=prices&model=gpt',
    )
    expect(legacyAdminTarget('/admin/usage/', '?dept=d1', '#top')).toBe('/admin/models/usage?dept=d1#top')
    expect(legacyAdminTarget('/admin/enterprise-apps', '', '')).toBe('/admin/login-methods')
    expect(legacyAdminTarget('/admin/unknown', '', '')).toBe('/admin')
  })
})

describe('模型与计费的页签（ADR-421）', () => {
  it('按权限集显示：模型要 admin.ai，计费与用量要 admin.billing，部门用量要 admin.usage', () => {
    expect(modelsTabs(['admin.ai', 'admin.billing', 'admin.usage'])).toEqual(['models', 'billing', 'usage'])
    expect(modelsTabs(['admin.billing', 'admin.usage'])).toEqual(['billing', 'usage'])
    expect(modelsTabs(['admin.billing'])).toEqual(['billing'])
    expect(modelsTabs([])).toEqual([])
  })
  it('当前页签由路径决定', () => {
    expect(modelsTabOf('/admin/models')).toBe('models')
    expect(modelsTabOf('/admin/models/billing')).toBe('billing')
    expect(modelsTabOf('/admin/models/usage')).toBe('usage')
  })
  it('入口 /admin/models：有 admin.ai 时就是模型页，否则跳到第一个能看的页签', () => {
    expect(modelsHome(['admin.ai', 'admin.billing'])).toBe('models')
    expect(modelsHome(['admin.billing', 'admin.usage'])).toBe('/admin/models/billing')
    expect(modelsHome(['admin.usage'])).toBe('/admin/models/usage')
    expect(modelsHome([])).toBe('models')
  })
})
