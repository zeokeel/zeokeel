// 站点首页（branding.home，第 12.12.2 节）。
import type { UiManifest } from './manifest.ts'
import { type NavEntry, navEntries } from './navigation.ts'

function firstLink(entries: NavEntry[]): string | undefined {
  for (const e of entries) {
    if (e.to) return e.to
    const c = e.children ? firstLink(e.children) : undefined
    if (c) return c
  }
  return undefined
}

/**
 * 站点首页地址：auto → Navigation 第一项（无 Navigation 时为第一个可读对象的列表）；todo → 我的待办；
 * 视图名 → 该视图（视图不存在或不可读时按 auto）。没有任何可打开的页面时返回 undefined。
 */
export function homeTarget(app: string, m: UiManifest, home: string | undefined, base: string): string | undefined {
  if (home === 'todo') return `${base}/approvals?tab=tasks`
  if (home && home !== 'auto') {
    const v = m.views?.[home]
    if (v && m.objects[v.spec.object]) return `${base}/views/${encodeURIComponent(home)}`
  }
  return firstLink(navEntries(app, m, base))
}
