import type { NavItem } from '../features/types.ts'

/** 用户菜单中的一项：路径与 i18n 文案键。 */
export interface UserMenuEntry {
  key: string
  path: string
  label: string
}

/** 有对应个人设置页（且本人可见）时才出现的快捷入口。 */
const SHORTCUTS: readonly UserMenuEntry[] = [
  { key: 'skills', path: '/me/skills', label: 'chrome.user.skills' },
  { key: 'usage', path: '/me/usage', label: 'chrome.user.usage' },
]

/**
 * 头像菜单（ADR-351，参考通用 AI 助手产品）：账户信息之后只有 "设置"（/me 设置页，左侧导航列出全部个人设置，
 * 门户用户也有）、"技能与连接"、"用量" 三个入口，再是外观与退出。原先平铺的十几项个人设置（ADR-121）收进设置页。
 * items 为当前用户可见的导航项（useNav('me')，已按权限过滤）。
 */
export function userMenuEntries(items: readonly NavItem[]): UserMenuEntry[] {
  const visible = new Set(items.filter((i) => i.group === 'me').map((i) => i.path))
  return [
    { key: 'settings', path: '/me', label: 'chrome.user.settings' },
    ...SHORTCUTS.filter((s) => visible.has(s.path)),
  ]
}
