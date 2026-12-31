/** 构建工作室的二级导航（第 12.11.3 节；路由见第 12.2 节）。path 相对 /studio/:app。 */
export const STUDIO_NAV = [
  { key: 'overview', path: '', label: 'studioNav.overview' },
  { key: 'build', path: 'build', label: 'studioNav.build' },
  { key: 'model', path: 'model', label: 'studioNav.model' },
  { key: 'flows', path: 'flows', label: 'studioNav.flows', also: ['runs'] },
  { key: 'pages', path: 'pages', label: 'studioNav.pages' },
  { key: 'roles', path: 'roles', label: 'studioNav.roles' },
  { key: 'test', path: 'test', label: 'studioNav.test' },
  { key: 'publish', path: 'publish', label: 'studioNav.publish', also: ['versions'] },
  { key: 'settings', path: 'settings', label: 'studioNav.settings' },
  { key: 'advanced', path: 'advanced', label: 'studioNav.advanced' },
] as const

export type StudioNavKey = (typeof STUDIO_NAV)[number]['key'] | 'runs'

export interface StudioNavItem {
  key: StudioNavKey
  path: string
  label: string
  also?: readonly string[]
}

/** 主组：AI 构建与发布主流程（ADR-555）；其余手工设计器 / 设置收进默认折叠的 "手动编辑" 子菜单。 */
export const STUDIO_PRIMARY_KEYS = ['overview', 'build', 'test', 'publish'] as const

/** 把导航分成主组与手动编辑组；主组顺序固定为 概览 → AI 构建 → 测试版 → 发布与版本。 */
export function studioNavGroups(items: readonly StudioNavItem[] = STUDIO_NAV): {
  primary: StudioNavItem[]
  manual: StudioNavItem[]
} {
  const primarySet = new Set<string>(STUDIO_PRIMARY_KEYS)
  const primary: StudioNavItem[] = []
  for (const key of STUDIO_PRIMARY_KEYS) {
    const item = items.find((n) => n.key === key)
    if (item) primary.push(item)
  }
  return { primary, manual: items.filter((n) => !primarySet.has(n.key)) }
}

/** 只有业务管理员时的 "应用设置"：角色与成员、运行记录（第 12.11.3 节）。 */
const MANAGE_NAV: readonly StudioNavItem[] = [
  { key: 'roles', path: 'roles', label: 'studioNav.members' },
  { key: 'runs', path: 'runs', label: 'studioNav.runs' },
]

/** 本人在该应用的权限摘要（platform.me.permissions.apps[]）。 */
export interface StudioAccess {
  develop: boolean
  manage: boolean
}

/**
 * 工作室侧栏（第 12.11.3 节，ADR-229、232）：负责人 / 开发者为完整的构建工作室；
 * 只有业务管理员时标题为 "应用设置"，只有角色与成员、运行记录；没有权限（或未加载）时为空。
 */
export function studioNavFor(access: StudioAccess | undefined): { title: string; items: readonly StudioNavItem[] } {
  if (access?.develop) return { title: 'shell.studio', items: STUDIO_NAV }
  if (access?.manage) return { title: 'shell.appSettings', items: MANAGE_NAV }
  return { title: 'shell.studio', items: [] }
}

/** 应用卡片、站点用户菜单上的入口：负责人 / 开发者 "构建工作室"，业务管理员 "应用设置"（第 20.6.2 节）。 */
export function studioEntry(
  app: string,
  access: StudioAccess | undefined,
): { to: string; kind: 'studio' | 'settings' } | undefined {
  const base = `/studio/${encodeURIComponent(app)}`
  if (access?.develop) return { to: base, kind: 'studio' }
  if (access?.manage) return { to: `${base}/roles`, kind: 'settings' }
  return undefined
}

/** 当前路径对应的工作室导航项（/studio/:app 为概览；versions 归入 "发布与版本"、runs 归入 "流程与审批"）。 */
export function studioSelected(pathname: string, items: readonly StudioNavItem[] = STUDIO_NAV): StudioNavKey {
  const seg = /^\/studio\/[^/]+\/?([^/]*)/.exec(pathname)?.[1] ?? ''
  for (const n of items) {
    if (n.path === seg || n.also?.includes(seg)) return n.key
  }
  return items[0]?.key ?? 'overview'
}
