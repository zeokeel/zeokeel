import { describe, expect, it } from 'vitest'
import { adminSections } from '../../shell/consoleNav.ts'
import { type Persona, permsOf } from '../../test-fixtures/permissions.fixtures.ts'
import { features } from '../index.ts'
import { visibleNav } from '../nav.ts'

describe('平台管理导航：运行环境、助理设置与模型与计费', () => {
  it('路径与分组：/admin/runtime、/admin/assistant、/admin/models 归「AI」', () => {
    const nav = features.nav.filter((i) => i.group === 'platform-admin')
    expect(nav.find((i) => i.key === 'runtime')?.path).toBe('/admin/runtime')
    expect(nav.find((i) => i.key === 'models')?.path).toBe('/admin/models')
    expect(nav.find((i) => i.key === 'assistant')?.path).toBe('/admin/assistant')
    const ai =
      adminSections(nav)
        .find((s) => s.key === 'ai')
        ?.items.map((i) => i.key) ?? []
    expect(ai).toEqual(expect.arrayContaining(['runtime', 'models', 'assistant']))
  })

  it('助理设置只对 platform_admin；运行环境只对 platform_admin；普通用户均不可见', () => {
    const keys = (p: Persona) => visibleNav(features.nav, 'platform-admin', { perms: permsOf(p) }).map((i) => i.key)
    expect(keys('platformAdmin')).toContain('assistant')
    expect(keys('orgAdmin')).not.toContain('assistant')
    expect(keys('platformAdmin')).toContain('runtime')
    expect(keys('orgAdmin')).not.toContain('runtime')
    expect(keys('auditor')).not.toContain('runtime')
    expect(keys('employee')).not.toContain('runtime')
    expect(keys('employee')).not.toContain('models')
  })
})
