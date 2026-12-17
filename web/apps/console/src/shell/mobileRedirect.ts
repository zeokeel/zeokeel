// 手机访问桌面地址时进入手机版（B12，ADR-354；第 12.12.5 节）：后端只对 /a、/t 按 User-Agent 跳转，
// 平台页面（首页、AI 工作台、待办、个人设置、知识库）由前端在触屏且窄屏时跳到 /m 下的同一页面；没有手机版的页面不跳。
// 应用站点 /a、/t 仍由后端按 User-Agent 跳转（能打开桌面站点说明本人选了桌面版），前端不再跳。
// 用户在手机版选 "打开桌面版"（/?desktop=1）后，本次会话记住选择，不再跳回。

/** 本次会话选择了电脑版（sessionStorage）。 */
export const DESKTOP_CHOICE_KEY = 'zeokeel.preferDesktop'

const NARROW = 768

const EXACT: Readonly<Record<string, string>> = {
  '/': '/m/',
  '/apps': '/m/',
  '/todo': '/m/todo',
  '/me': '/m/me',
  '/me/notifications': '/m/notifications',
  '/me/delegate': '/m/me/delegate',
  '/me/notification-settings': '/m/me/notification-settings',
  '/me/assistant-rules': '/m/me/assistant-rules',
  '/assistant': '/m/assistant',
  '/assistant/files': '/m/assistant/files',
  // 手机版有对应页面（U14，ADR-370）
  '/assistant/knowledge': '/m/assistant/knowledge',
  '/assistant/memory': '/m/me/memory',
  '/assistant/skills': '/m/me/skills',
  '/me/mcp-connections': '/m/me/mcp',
  '/me/connectors': '/m/me/connectors',
}

/** 桌面地址对应的手机版地址；没有手机版时返回 undefined。 */
export function mobilePathFor(pathname: string, search = '', hash = ''): string | undefined {
  const p = pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname
  let to = EXACT[p]
  // 对话与知识库（U14，ADR-370）：手机上用手机版外壳打开同一地址，助理回答里的知识库链接也能直接打开
  if (!to && /^\/assistant\/(c|knowledge)\/[^/]+$/.test(p)) to = `/m${p}`
  // 任务记录、定时任务、记忆等在手机上没有单独页面，回到手机版助理
  if (!to && p.startsWith('/assistant/')) to = '/m/assistant'
  return to === undefined ? undefined : to + search + hash
}

export function shouldUseMobile(env: {
  coarse: boolean
  width: number
  search: string
  preferDesktop: boolean
}): boolean {
  if (!env.coarse || env.width >= NARROW || env.preferDesktop) return false
  return new URLSearchParams(env.search).get('desktop') !== '1'
}

/**
 * 首次进入桌面端时调用一次：选了电脑版就记住；该去手机版就整页跳转（手机版是另一个前端产物，不能在本 SPA 内导航）。
 * 返回是否已经开始跳转。
 */
export function redirectToMobileIfNeeded(loc: { pathname: string; search: string; hash: string }): boolean {
  if (typeof window === 'undefined') return false
  const { pathname, search, hash } = loc
  let prefer = false
  try {
    if (new URLSearchParams(search).get('desktop') === '1') sessionStorage.setItem(DESKTOP_CHOICE_KEY, '1')
    prefer = sessionStorage.getItem(DESKTOP_CHOICE_KEY) === '1'
  } catch {}
  const coarse = window.matchMedia?.('(pointer: coarse)').matches ?? false
  if (!shouldUseMobile({ coarse, width: window.innerWidth, search, preferDesktop: prefer })) return false
  const to = mobilePathFor(pathname, search, hash)
  if (!to) return false
  window.location.replace(to)
  return true
}
