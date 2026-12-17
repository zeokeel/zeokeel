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
