/**
 * v1 旧地址 → v2（第 12.2 节，保留一个大版本）：
 * - `/apps/:app/admin/*` → `/studio/:app/*`（dsl → advanced/dsl，migrations → versions，drift / trash → advanced/*，
 *   secrets / bi → settings/*，modeling → model，与工作室同名的保持，其余 → 概览）；
 * - `/apps/:app/assistant` → `/studio/:app/build`；
 * - `/apps/:app/*`（其余）→ `/a/:app/*`（子路径相同）。
 */
const ADMIN_MAP: Readonly<Record<string, string>> = {
  dsl: 'advanced/dsl',
  migrations: 'versions',
  drift: 'advanced/drift',
  trash: 'advanced/trash',
  secrets: 'settings/secrets',
  bi: 'settings/bi',
  modeling: 'model',
}

/** 构建工作室中与 v1 应用管理同名的一级页面。 */
const STUDIO_PAGES: ReadonlySet<string> = new Set([
  'build',
  'model',
  'flows',
  'pages',
  'roles',
  'test',
  'publish',
  'versions',
  'settings',
  'advanced',
])

const LEGACY = /^\/apps\/([^/]+)(?:\/(.*))?$/

/** 旧地址对应的新地址；不是旧地址（/apps/:app/…）时返回 undefined。 */
export function legacyRedirect(pathname: string, search = '', hash = ''): string | undefined {
  const m = LEGACY.exec(pathname)
  if (!m?.[1]) return undefined
  const app = m[1]
  const rest = (m[2] ?? '').replace(/\/+$/, '')
  const parts = rest === '' ? [] : rest.split('/')
  let to: string
  if (parts[0] === 'admin') {
    const [, page, ...tail] = parts
    const mapped = page ? (ADMIN_MAP[page] ?? (STUDIO_PAGES.has(page) ? page : undefined)) : undefined
    to = mapped ? [`/studio/${app}`, mapped, ...tail].join('/') : `/studio/${app}`
  } else if (parts[0] === 'assistant') {
    to = `/studio/${app}/build`
  } else {
    to = [`/a/${app}`, ...parts].join('/')
  }
  return to + search + hash
}
