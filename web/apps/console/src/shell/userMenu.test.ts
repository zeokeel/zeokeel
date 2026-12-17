import { describe, expect, it } from 'vitest'
import type { NavItem } from '../features/types.ts'
import { userMenuEntries } from './userMenu.ts'

const me = (key: string, path: string, order: number): NavItem => ({ key, group: 'me', label: `l.${key}`, path, order })

describe('userMenuEntries（头像菜单精简分组，ADR-351；取代 ADR-121 的平铺）', () => {
  it('只有 设置 · 技能与连接 · 用量 三个入口；其余个人设置收进 /me 设置页的左侧导航', () => {
    const items = [
      me('api-tokens', '/me/api-tokens', 40),
      me('security', '/me/security', 10),
      me('delegate', '/me/delegate', 32),
      me('preferences', '/me/preferences', 20),
      me('notification-settings', '/me/notification-settings', 25),
      me('consents', '/me/consents', 30),
      me('skills', '/me/skills', 37),
      me('usage', '/me/usage', 38),
      me('mcp', '/me/mcp', 35),
    ]
    expect(userMenuEntries(items).map((e) => [e.key, e.path, e.label])).toEqual([
      ['settings', '/me', 'chrome.user.settings'],
      ['skills', '/me/skills', 'chrome.user.skills'],
      ['usage', '/me/usage', 'chrome.user.usage'],
    ])
  })

  it('看不到技能、用量（没有权限）时不显示，"设置" 总在', () => {
    expect(userMenuEntries([me('preferences', '/me/preferences', 20)]).map((e) => e.key)).toEqual(['settings'])
  })

  it('其他分组的导航项忽略', () => {
    const out = userMenuEntries([{ key: 'usage', group: 'main', label: 'x', path: '/x' }])
    expect(out.map((e) => e.key)).toEqual(['settings'])
  })
})
