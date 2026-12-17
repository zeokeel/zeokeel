import { appPermission, type MePermissions } from '@zeokeel/api-client'
import type { NavGroup, NavItem, NavRequires } from './types.ts'

export interface NavContext {
  /** 当前应用（app / app-admin 分组、构建工作室）。 */
  app?: string
  /** /api/capabilities 返回的能力 ID；未加载时为 undefined（需要能力的项隐藏）。 */
  caps?: ReadonlySet<string>
  /** platform.me.permissions；未加载时为 undefined（需要权限集的项隐藏）。 */
  perms?: MePermissions
}

/**
 * 构建工作室页面的访问条件（第 8.3.1、12.11.3、12.11.5 节）：结构类页面给负责人 / 开发者；
 * "角色与成员"、"运行记录" 另给业务管理员（"应用设置"）。导航与路由守卫共用。
 */
export const STUDIO_DEVELOP = { appAbility: 'develop' } as const satisfies NavRequires
export const STUDIO_MANAGE = { appAbility: ['develop', 'manage'] } as const satisfies NavRequires

const APP_GROUPS: ReadonlySet<NavGroup> = new Set(['app', 'app-admin'])

const listOf = <T extends string>(v: T | readonly T[]): readonly T[] => (typeof v === 'string' ? [v] : v)

export type RequiresState = 'ok' | 'denied' | 'loading'

/**
 * 导航项与路由守卫共用的判定（第 12.11.5 节，ADR-232）：所需数据（权限集、能力集）未加载为 loading；
 * 全部条件满足为 ok，否则 denied。
 */
export function requiresState(req: NavRequires | undefined, ctx: NavContext): RequiresState {
  if (!req) return 'ok'
  const needPerms = req.ability !== undefined || req.appAbility !== undefined
  const needCaps = req.capability !== undefined
  if ((needPerms && !ctx.perms) || (needCaps && !ctx.caps)) return 'loading'
  const perms = ctx.perms
  if (req.ability !== undefined && !listOf(req.ability).some((a) => perms?.abilities.includes(a))) return 'denied'
  if (req.appAbility !== undefined) {
    const ap = appPermission(perms, ctx.app ?? '')
    if (!ap || !listOf(req.appAbility).some((k) => ap[k])) return 'denied'
  }
  if (req.capability !== undefined) {
    const caps = ctx.caps
    if (!listOf(req.capability).some((c) => caps?.has(c.replaceAll('{app}', ctx.app ?? '')))) return 'denied'
  }
  return 'ok'
}

/** 某个分组中当前用户可见的导航项（保持输入顺序）。 */
export function visibleNav(items: readonly NavItem[], group: NavGroup, ctx: NavContext): NavItem[] {
  return items.filter((i) => i.group === group && requiresState(i.requires, ctx) === 'ok')
}

/** 导航项的链接：应用管理分组拼到构建工作室 /studio/:app 下，应用分组拼到 /apps/:app 下（v1 地址，经重定向进入站点）。 */
export function navHref(item: NavItem, app?: string): string {
  if (!APP_GROUPS.has(item.group)) return item.path
  const rel = item.path.replace(/^\/+/, '')
  const base = `/${item.group === 'app-admin' ? 'studio' : 'apps'}/${encodeURIComponent(app ?? '')}`
  return rel ? `${base}/${rel}` : base
}

/** 前缀最长匹配 pathname 的导航项（按路径段匹配）。 */
export function selectedNavKey(items: readonly NavItem[], pathname: string, app?: string): string | undefined {
  let best: { key: string; len: number } | undefined
  for (const i of items) {
    const href = navHref(i, app).split('?')[0] ?? ''
    const ok = href === '/' ? pathname === '/' : pathname === href || pathname.startsWith(`${href}/`)
    if (ok && (!best || href.length > best.len)) best = { key: i.key, len: href.length }
  }
  return best?.key
}
