import { describe, expect, it } from 'vitest'
import { adminSections } from '../../shell/consoleNav.ts'
import { permsOf } from '../../test-fixtures/permissions.fixtures.ts'
import { visibleNav } from '../nav.ts'
import { nav } from './routes.tsx'

describe('平台管理导航中的 “模型与计费”（ADR-421）', () => {
  const models = nav.find((i) => i.key === 'models')
  it('一个入口 /admin/models，模型、计费与用量、部门用量是它下面的页签', () => {
    expect(models?.path).toBe('/admin/models')
    expect(models?.group).toBe('platform-admin')
    for (const k of ['ai', 'billing', 'usage', 'idp', 'enterprise-apps'])
      expect(nav.find((i) => i.key === k)).toBeUndefined()
  })
  it('AI 助理分组：模型与计费 → 助理设置 → 技能 → 运行环境 → 浏览器插件 → 定时任务（用户追加 3）', () => {
    const sections = adminSections(nav.filter((i) => i.group === 'platform-admin'))
    expect(sections.find((s) => s.key === 'ai')?.items.map((i) => i.key)).toEqual([
      'models',
      'assistant',
      'skills',
      'runtime',
      'browser',
      'routines',
    ])
  })
  it('平台管理员、分级管理员（只有计费与部门用量）、审计员（只有计费）都能看到；普通员工看不到', () => {
    for (const p of ['platformAdmin', 'orgAdmin', 'auditor'] as const) {
      expect(visibleNav(nav, 'platform-admin', { perms: permsOf(p) }).map((i) => i.key)).toContain('models')
    }
    expect(visibleNav(nav, 'platform-admin', { perms: permsOf('employee') }).map((i) => i.key)).not.toContain('models')
  })
})
