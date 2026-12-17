import { navHref } from '../features/nav.ts'
import type { NavItem } from '../features/types.ts'
import { adminNavSections, sidebarContext } from './consoleNav.ts'

/**
 * 统一外壳（第 12.11.1 节，ADR-424）里左侧栏显示什么：
 * - `ai`：AI 侧栏（新对话、两行图标、"应用（N）"、对话列表）——默认；
 * - `admin`：管理后台分组导航（/admin/*，顶部 "返回 AI"）；
 * - `me`：个人设置导航；`studio`：构建工作室二级导航（都带 "返回 AI"）。
 */
export type ShellContext = { kind: 'ai' } | { kind: 'admin' } | { kind: 'me' } | { kind: 'studio'; app: string }

export function shellContext(pathname: string): ShellContext {
  if (pathname === '/admin' || pathname.startsWith('/admin/')) return { kind: 'admin' }
  const c = sidebarContext(pathname)
  return c.kind === 'main' ? { kind: 'ai' } : c
}

/** "管理后台" 入口：按分组顺序第一个可见管理项；没有任何管理项时不显示入口。 */
export function adminEntryHref(items: readonly NavItem[]): string | undefined {
  const first = adminNavSections(items)[0]?.items[0]
  return first ? navHref(first) : undefined
}

/** "返回 AI" 的目标：AI 首页（新对话）。 */
export const AI_HOME = '/assistant'
