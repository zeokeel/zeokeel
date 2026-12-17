import { describe, expect, it } from 'vitest'
import type { NavItem } from '../features/types.ts'
import { documentTitle, pageTitleKey } from './pageTitle.ts'

const nav: NavItem[] = [
  { key: 'audit', group: 'platform-admin', label: 'audit.title', path: '/admin/audit', order: 60 },
  { key: 'jobs', group: 'me', label: 'jobs.mine', path: '/me/jobs', order: 40 },
  { key: 'notifications', group: 'main', label: 'notification.title', path: '/me/notifications', order: 10 },
  { key: 'approvals', group: 'app', label: 'app.approvals', path: 'approvals', order: 10 },
]

describe('浏览器标签名（document.title）', () => {
  it('按路径取页面标题：导航项优先于外壳分组', () => {
    expect(pageTitleKey('/', nav)).toBe('shell.workbench')
    expect(pageTitleKey('/apps', nav)).toBe('shell.myApps')
    expect(pageTitleKey('/admin/audit', nav)).toBe('audit.title')
    expect(pageTitleKey('/admin', nav)).toBe('shell.platformAdmin')
    expect(pageTitleKey('/me/jobs', nav)).toBe('jobs.mine')
    expect(pageTitleKey('/me/notifications', nav)).toBe('notification.title')
    expect(pageTitleKey('/studio/crm/model', nav)).toBe('shell.studio')
    expect(pageTitleKey('/templates/crm', nav)).toBe('shell.templates')
  })
  it('应用站点由站点自己设置；未知页面只有品牌名', () => {
    expect(pageTitleKey('/a/crm/customer', nav)).toBeNull()
    expect(pageTitleKey('/t/crm', nav)).toBeNull()
    expect(pageTitleKey('/confirm/1', nav)).toBeUndefined()
  })
  it('格式为 “<页面> · <品牌名>”', () => {
    expect(documentTitle('审计查询', 'ZeoKeel')).toBe('审计查询 · ZeoKeel')
    expect(documentTitle(undefined, 'ZeoKeel')).toBe('ZeoKeel')
  })
})
