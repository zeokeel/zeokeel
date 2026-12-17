// 旧地址跳转（ADR-421）：按当前路径查新地址，查询参数与锚点保留。只被按需加载的跳转页引用。
import { LEGACY_ADMIN_PATHS } from './adminPaths.ts'

export function legacyAdminTarget(pathname: string, search: string, hash: string): string {
  const to = LEGACY_ADMIN_PATHS[pathname.replace(/^\/+|\/+$/g, '')] ?? '/admin'
  return `${to}${search}${hash}`
}
