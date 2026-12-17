import { describe, expect, it } from 'vitest'
import { adminSections } from '../../shell/consoleNav.ts'
import { permsOf } from '../../test-fixtures/permissions.fixtures.ts'
import { features } from '../index.ts'
import { visibleNav } from '../nav.ts'

describe('平台管理导航：浏览器站点黑名单 与 Skill 分发', () => {
  const platformAdmin = () => features.nav.filter((i) => i.group === 'platform-admin')

  it('路径、分组：浏览器插件与 Skill 都归「AI 助理」（ADR-209）', () => {
    const nav = platformAdmin()
    expect(nav.find((i) => i.key === 'browser')?.path).toBe('/admin/browser')
    expect(nav.find((i) => i.key === 'skills')?.path).toBe('/admin/skills')
    const sections = adminSections(nav)
    expect(sections.find((s) => s.key === 'ai')?.items.map((i) => i.key)).toContain('browser')
    expect(sections.find((s) => s.key === 'ai')?.items.map((i) => i.key)).toContain('skills')
  })

  it('浏览器插件只对平台管理员；Skill 对平台管理员与分级管理员可见；审计员都不可见（按权限集）', () => {
    const keys = (p: Parameters<typeof permsOf>[0]) =>
      visibleNav(features.nav, 'platform-admin', { perms: permsOf(p) }).map((i) => i.key)
    expect(keys('platformAdmin')).toContain('browser')
    expect(keys('platformAdmin')).toContain('skills')
    expect(keys('orgAdmin')).not.toContain('browser')
    expect(keys('orgAdmin')).toContain('skills')
    expect(keys('auditor')).not.toContain('browser')
    expect(keys('auditor')).not.toContain('skills')
  })
})
