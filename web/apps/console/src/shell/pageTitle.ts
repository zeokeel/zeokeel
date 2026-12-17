import type { NavItem } from '../features/types.ts'

/** 外壳固定页面的标题（i18n 键）；按路径段前缀匹配，取最长的一项。 */
const FIXED: ReadonlyArray<readonly [string, string]> = [
  ['/', 'shell.workbench'],
  ['/apps', 'shell.myApps'],
  ['/todo', 'todo.title'],
  ['/templates', 'shell.templates'],
  ['/new', 'shell.newApp'],
  ['/studio', 'shell.studio'],
  ['/admin', 'shell.platformAdmin'],
  ['/me', 'shell.personal'],
  ['/login', 'login.title'],
]

/** 应用站点（/a/:app、/t/:app）的标签名由站点按应用品牌设置（useDocumentBranding），这里不处理。 */
const SITE = /^\/(a|t)(\/|$)/

const under = (pathname: string, href: string) =>
  href === '/' ? pathname === '/' : pathname === href || pathname.startsWith(`${href}/`)

/**
 * 页面标题的 i18n 键：平台管理、个人设置等导航项（不含应用内导航）与外壳固定页面中路径最长的匹配。
 * 应用站点返回 null（不由这里设置标题）；未知页面返回 undefined（只显示品牌名）。
 */
export function pageTitleKey(pathname: string, nav: readonly NavItem[]): string | null | undefined {
  if (SITE.test(pathname)) return null
  let best: { key: string; len: number } | undefined
  const consider = (href: string, key: string) => {
    if (under(pathname, href) && (!best || href.length > best.len)) best = { key, len: href.length }
  }
  for (const [href, key] of FIXED) consider(href, key)
  for (const i of nav) {
    if (i.group === 'app' || i.group === 'app-admin') continue
    consider(i.path.split('?')[0] ?? '', i.label)
  }
  return best?.key
}

/** 浏览器标签名："<页面> · <品牌名>"；没有页面名时只有品牌名。 */
export function documentTitle(page: string | undefined, brand: string): string {
  return page && page !== brand ? `${page} · ${brand}` : brand
}
