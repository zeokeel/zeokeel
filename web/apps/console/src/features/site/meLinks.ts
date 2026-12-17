import type { NavItem } from '../types.ts'

/** 站点 "个人设置" 页的一项：label / desc 为 i18n 键。 */
export interface SiteMeLink {
  key: string
  label: string
  desc?: string
  to: string
}

/** 站点里另有固定入口的个人设置（不从导航中重复列出）。 */
const FIXED = new Set(['/me/preferences', '/me/saved-views', '/me/security', '/me/consents'])

/** 站点里改用更贴切的文案："我的任务" 在站点中指审批待办，后台任务改称 "导入导出与后台任务"。 */
const LABEL: Record<string, string> = { jobs: 'site.me.jobs' }

const DESC: Record<string, string> = {
  delegate: 'site.me.delegateDesc',
  'notification-settings': 'site.me.notifyDesc',
  jobs: 'site.me.jobsDesc',
}

/**
 * /a/:app/me 的入口（第 12.12.2 节，ADR-121）：偏好、保存的视图、本应用的审批待办，
 * 其后为当前用户可见的其他个人设置（审批委托、通知设置、后台任务、API 令牌、外部连接等，按 order），
 * 最后是账号与安全。nav 为 useNav('me') 的结果（已按权限过滤）。
 */
export function siteMeLinks(base: string, nav: readonly NavItem[]): SiteMeLink[] {
  const extra = nav
    .filter((i) => i.group === 'me' && !FIXED.has(i.path))
    .map((i, idx) => ({ i, idx }))
    .sort((a, b) => (a.i.order ?? 100) - (b.i.order ?? 100) || a.idx - b.idx)
    .map(({ i }): SiteMeLink => {
      const desc = DESC[i.key]
      return { key: i.key, label: LABEL[i.key] ?? i.label, to: i.path, ...(desc ? { desc } : {}) }
    })
  return [
    { key: 'preferences', label: 'site.me.preferences', to: '/me/preferences' },
    { key: 'saved-views', label: 'site.me.savedViews', to: '/me/saved-views' },
    { key: 'tasks', label: 'site.me.tasks', to: `${base}/approvals?tab=tasks` },
    ...extra,
    { key: 'security', label: 'site.me.security', desc: 'site.me.securityDesc', to: '/me/security' },
  ]
}
