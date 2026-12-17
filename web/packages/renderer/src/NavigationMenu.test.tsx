import { NAV_ICON_FALLBACK, navIcon } from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'
import { NavigationMenu, selectedNavKeys } from './NavigationMenu.tsx'
import { render } from './testing.tsx'

describe('NavigationMenu（antd Menu 侧边栏）', () => {
  it('渲染分组与菜单项；内置项无标题时使用默认文案', async () => {
    const html = await render(
      <NavigationMenu
        entries={[
          { key: 'g0', label: '销售', children: [{ key: 'object:c', label: '客户', to: '/apps/a/objects/c' }] },
          { key: 'builtin:notifications', to: '/me/notifications', builtin: 'notifications' },
        ]}
        selected="/apps/a/objects/c"
        onNavigate={() => {}}
      />,
    )
    expect(html).toContain('销售')
    expect(html).toContain('客户')
    expect(html).toContain('通知')
  })

  it('菜单项是真实链接（可在新标签页打开）', async () => {
    const html = await render(
      <NavigationMenu entries={[{ key: 'object:c', label: '客户', to: '/a/x/objects/c' }]} onNavigate={() => {}} />,
    )
    expect(html).toMatch(/<a [^>]*href="\/a\/x\/objects\/c"[^>]*>客户<\/a>/)
  })
})

describe('菜单图标（ADR-136）', () => {
  it('侧栏菜单项显示图标：DSL 图标库名称与默认图标名都能解析', async () => {
    const html = await render(
      <NavigationMenu
        entries={[
          { key: 'g0', label: '销售', icon: 'trophy', children: [{ key: 'v', label: '表', to: '/x', icon: 'table' }] },
          { key: 'b', to: '/n', builtin: 'notifications', icon: 'bell' },
        ]}
        onNavigate={() => {}}
      />,
    )
    expect(html).toContain('anticon-trophy')
    expect(html).toContain('anticon-bell')
    for (const n of ['folder', 'profile', 'table', 'project', 'calendar', 'dashboard', 'pie-chart', 'schedule']) {
      expect(navIcon(n), n).not.toBe(NAV_ICON_FALLBACK)
    }
    for (const n of ['apartment', 'file-text', 'check-square', 'audit', 'bell', 'trophy', 'team']) {
      expect(navIcon(n), n).not.toBe(NAV_ICON_FALLBACK)
    }
  })

  it('未知图标名与未给图标时用通用图标（折叠后不出现截断的单字）', async () => {
    expect(navIcon('no-such-icon')).toBe(NAV_ICON_FALLBACK)
    expect(navIcon(undefined)).toBe(NAV_ICON_FALLBACK)
    const html = await render(
      <NavigationMenu entries={[{ key: 'o', label: '客户', to: '/x' }]} onNavigate={() => {}} collapsed />,
    )
    expect(html).toContain('ant-menu-item-icon')
  })

  it('顶部菜单（horizontal）不显示图标，保持紧凑', async () => {
    const html = await render(
      <NavigationMenu
        mode="horizontal"
        entries={[{ key: 'o', label: '客户', to: '/x', icon: 'team' }]}
        onNavigate={() => {}}
      />,
    )
    expect(html).not.toContain('anticon-team')
  })
})

describe('selectedNavKeys（当前页高亮）', () => {
  const entries = [
    { key: 'g0', label: '销售', children: [{ key: 'object:c', label: '客户', to: '/a/x/objects/c' }] },
    { key: 'view:v', label: '看板', to: '/a/x/views/v' },
    { key: 'builtin:my_tasks', to: '/a/x/approvals?tab=tasks', builtin: 'my_tasks' as const },
  ]
  it('精确匹配或记录详情等下级页面', () => {
    expect(selectedNavKeys(entries, '/a/x/objects/c')).toEqual(['object:c'])
    expect(selectedNavKeys(entries, '/a/x/objects/c/0193/edit')).toEqual(['object:c'])
    expect(selectedNavKeys(entries, '/a/x/approvals?tab=tasks')).toEqual(['builtin:my_tasks'])
    expect(selectedNavKeys(entries, '/a/x/objects/cc')).toEqual([])
    expect(selectedNavKeys(entries, undefined)).toEqual([])
  })
})

describe('NavigationMenu 顶部模式', () => {
  it('mode = horizontal 时渲染横向菜单', async () => {
    const html = await render(
      <NavigationMenu
        mode="horizontal"
        entries={[{ key: 'view:v', label: '看板', to: '/a/x/views/v' }]}
        onNavigate={() => {}}
      />,
    )
    expect(html).toContain('ant-menu-horizontal')
  })
})
