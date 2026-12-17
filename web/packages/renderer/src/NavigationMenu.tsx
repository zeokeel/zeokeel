import { useTranslation } from '@zeokeel/i18n'
import { navIcon } from '@zeokeel/ui'
import { Menu, type MenuProps } from 'antd'
import type { NavEntry } from './navigation.ts'

const BUILTIN_KEY = { my_tasks: 'nav.myTasks', my_approvals: 'nav.myApprovals', notifications: 'nav.notifications' }

export interface NavigationMenuProps {
  entries: readonly NavEntry[]
  /** 当前路径（含查询串），用于高亮。 */
  selected?: string
  onNavigate: (to: string) => void
  /** inline（侧边栏，默认）或 horizontal（顶部菜单，branding.navLayout = top）。 */
  mode?: 'inline' | 'horizontal'
  /** 侧边栏折叠。 */
  collapsed?: boolean
}

function flatten(entries: readonly NavEntry[]): NavEntry[] {
  return entries.flatMap((e) => (e.children ? flatten(e.children) : [e]))
}

/** 当前页对应的菜单项：链接与当前地址相同，或当前地址是其下级页面（记录详情、新建等）；取最长匹配。 */
export function selectedNavKeys(entries: readonly NavEntry[], selected: string | undefined): string[] {
  if (!selected) return []
  const path = selected.split('?')[0] ?? ''
  let best: NavEntry | undefined
  let bestLen = -1
  for (const e of flatten(entries)) {
    if (!e.to) continue
    if (e.to === selected) return [e.key]
    const to = e.to.split('?')[0] ?? ''
    if (!e.to.includes('?') && (path === to || path.startsWith(`${to}/`)) && to.length > bestLen) {
      best = e
      bestLen = to.length
    }
  }
  return best ? [best.key] : []
}

/** Navigation → antd Menu 侧边栏（第 12.3.2 节）。 */
export function NavigationMenu({ entries, selected, onNavigate, mode = 'inline', collapsed }: NavigationMenuProps) {
  const { t } = useTranslation()
  const byKey = new Map<string, NavEntry>()
  const toItem = (e: NavEntry): NonNullable<MenuProps['items']>[number] => {
    byKey.set(e.key, e)
    const text = e.label ?? (e.builtin ? t(BUILTIN_KEY[e.builtin]) : e.key)
    // 真实链接：可在新标签页打开、复制地址；普通单击仍由 Menu 的 onClick 单页导航
    const label = e.to ? (
      <a
        href={e.to}
        onClick={(ev) => {
          if (ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) {
            ev.stopPropagation()
            return
          }
          ev.preventDefault()
        }}
      >
        {text}
      </a>
    ) : (
      text
    )
    // 侧栏菜单带图标：折叠后只显示图标，悬停显示完整名称（ADR-136）；顶部菜单不带图标
    const Icon = navIcon(e.icon)
    const icon = inline ? { icon: <Icon /> } : {}
    return e.children
      ? { key: e.key, label, ...icon, children: e.children.map(toItem) }
      : { key: e.key, label, ...icon }
  }
  const inline = mode === 'inline'
  const items = entries.map(toItem)
  return (
    <Menu
      mode={mode}
      items={items}
      selectedKeys={selectedNavKeys(entries, selected)}
      {...(inline && !collapsed ? { defaultOpenKeys: entries.filter((e) => e.children).map((e) => e.key) } : {})}
      {...(inline && collapsed !== undefined ? { inlineCollapsed: collapsed } : {})}
      {...(inline ? {} : { style: { borderBottom: 'none', flex: 1, minWidth: 0 } })}
      onClick={({ key }) => {
        const to = byKey.get(key)?.to
        if (to) onNavigate(to)
      }}
    />
  )
}
