import { describe, expect, it } from 'vitest'
import { permsOf } from '../../test-fixtures/permissions.fixtures.ts'
import { features } from '../index.ts'
import { visibleNav } from '../nav.ts'

describe('个人设置导航：浏览器活动 / 我的 Skill / 用量', () => {
  it('三个入口在 me 分组、路径正确；任何登录用户都能看到（权限集 me.*，ADR-236）', () => {
    const find = (key: string) => features.nav.find((i) => i.group === 'me' && i.key === key)
    expect(find('browser')?.path).toBe('/me/browser')
    expect(find('skills')?.path).toBe('/me/skills')
    expect(find('usage')?.path).toBe('/me/usage')
    expect(find('browser')?.label).toBe('meBrowser.nav')
    expect(find('skills')?.label).toBe('meSkills.nav')
    expect(find('usage')?.label).toBe('meUsage.nav')
    expect(find('browser')?.requires).toEqual({ ability: 'me.browser' })
    expect(find('skills')?.requires).toEqual({ ability: 'me.skills' })
    expect(find('usage')?.requires).toEqual({ ability: 'me.usage' })
    const visible = visibleNav(features.nav, 'me', { perms: permsOf('employee'), caps: new Set() }).map((i) => i.key)
    expect(visible).toContain('browser')
    expect(visible).toContain('skills')
    expect(visible).toContain('usage')
  })
})
