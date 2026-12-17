// Navigation → 侧边栏菜单（第 5.12 节、第 12.3.2 节）。
import type { NavigationTypes } from '@zeokeel/schema-types'
import type { UiManifest } from './manifest.ts'
import { siteBase } from './site.tsx'

export type Builtin = 'my_tasks' | 'my_approvals' | 'notifications'

export interface NavEntry {
  key: string
  /** 显示名；省略时由界面按 builtin 取 i18n 文案。 */
  label?: string
  to?: string
  builtin?: Builtin
  /** 菜单图标名（DSL 的 icon，缺省按类型给默认值，ADR-136）；由 NavigationMenu 映射为图标。 */
  icon?: string
  children?: NavEntry[]
}

/** 缺省图标（ADR-136）：分组、对象列表、各类视图与内置页各有默认图标，侧栏折叠时仍可辨认。 */
const GROUP_ICON = 'folder'
const OBJECT_ICON = 'profile'
const VIEW_ICON: Record<string, string> = {
  table: 'table',
  kanban: 'project',
  calendar: 'calendar',
  dashboard: 'dashboard',
  pivot: 'pie-chart',
  gantt: 'schedule',
  tree: 'apartment',
  detail: 'file-text',
}
const BUILTIN_ICON: Record<Builtin, string> = {
  my_tasks: 'check-square',
  my_approvals: 'audit',
  notifications: 'bell',
}

const enc = encodeURIComponent

function builtinPath(base: string, b: Builtin): string {
  switch (b) {
    case 'my_tasks':
      return `${base}/approvals?tab=tasks`
    case 'my_approvals':
      return `${base}/approvals?tab=initiated`
    case 'notifications':
      return `${base}/notifications`
  }
}

function entry(base: string, m: UiManifest, it: NavigationTypes.NavItem, key: string): NavEntry | undefined {
  if (it.view) {
    const v = m.views?.[it.view]
    // 视图不存在或其对象不可读时不显示
    if (!v || !m.objects[v.spec.object]) return undefined
    return {
      key: `view:${it.view}`,
      label: it.title ?? v.title ?? it.view,
      to: `${base}/views/${enc(it.view)}`,
      icon: it.icon ?? VIEW_ICON[v.spec.type] ?? 'table',
    }
  }
  if (it.object) {
    const o = m.objects[it.object]
    if (!o) return undefined
    return {
      key: `object:${it.object}`,
      label: it.title ?? o.title ?? it.object,
      to: `${base}/objects/${enc(it.object)}`,
      icon: it.icon ?? OBJECT_ICON,
    }
  }
  if (it.builtin)
    return {
      key: `builtin:${it.builtin}`,
      label: it.title,
      to: builtinPath(base, it.builtin),
      builtin: it.builtin,
      icon: it.icon ?? BUILTIN_ICON[it.builtin],
    }
  if (it.children) {
    const children = it.children
      .map((c, i) => entry(base, m, c, `${key}-${i}`))
      .filter((x): x is NavEntry => x !== undefined)
    if (children.length === 0) return undefined
    return { key, label: it.title, icon: it.icon ?? GROUP_ICON, children }
  }
  return undefined
}

/**
 * navEntries：按 Navigation 生成菜单，按当前用户权限过滤；没有 Navigation 时列出全部可读对象。
 * base 是站点前缀（默认正式版 /a/<key>，测试版传 /t/<key>，第 12.12 节）。
 */
export function navEntries(app: string, m: UiManifest, base: string = siteBase(app)): NavEntry[] {
  const items = m.navigation?.items
  if (!items || items.length === 0) {
    return Object.entries(m.objects).map(([name, o]) => ({
      key: `object:${name}`,
      label: o.title ?? name,
      to: `${base}/objects/${enc(name)}`,
      icon: OBJECT_ICON,
    }))
  }
  return items.map((it, i) => entry(base, m, it, `g${i}`)).filter((x): x is NavEntry => x !== undefined)
}
