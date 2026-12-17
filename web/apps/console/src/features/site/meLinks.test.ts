import { describe, expect, it } from 'vitest'
import type { NavItem } from '../types.ts'
import { siteMeLinks } from './meLinks.ts'

const me = (key: string, path: string, order = 100): NavItem => ({ key, group: 'me', label: `l.${key}`, path, order })

describe('siteMeLinks（站点 "个人设置" 页的入口，缺口 3，ADR-121）', () => {
  it('固定入口之后列出可见的其他个人设置；偏好、保存的视图、安全、授权不重复', () => {
    const links = siteMeLinks('/a/crm', [
      me('security', '/me/security', 10),
      me('preferences', '/me/preferences', 20),
      me('consents', '/me/consents', 30),
      me('saved-views', '/me/saved-views', 40),
      me('delegate', '/me/delegate', 32),
      me('notification-settings', '/me/notification-settings', 25),
      me('jobs', '/me/jobs', 40),
    ])
    expect(links.map((l) => l.to)).toEqual([
      '/me/preferences',
      '/me/saved-views',
      '/a/crm/approvals?tab=tasks',
      '/me/notification-settings',
      '/me/delegate',
      '/me/jobs',
      '/me/security',
    ])
    expect(links.find((l) => l.key === 'delegate')).toMatchObject({ label: 'l.delegate', desc: 'site.me.delegateDesc' })
    expect(links.find((l) => l.key === 'jobs')).toMatchObject({ label: 'site.me.jobs' })
  })

  it('没有权限的项（不在可见导航中）不出现', () => {
    const links = siteMeLinks('/t/crm', [me('preferences', '/me/preferences')])
    expect(links.map((l) => l.key)).toEqual(['preferences', 'saved-views', 'tasks', 'security'])
  })
})
