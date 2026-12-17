import { type AppItemV2, appPermission } from '@zeokeel/api-client'
import { usePermissions } from '@zeokeel/renderer'

/** 本人在某应用的入口权限：优先权限集 apps[]，未列出时回退到 platform.app.list 的 myAccess（develop / manage，旧称 admin）。 */
export function appAccess(
  perms: Parameters<typeof appPermission>[0],
  app: string,
  listed?: Pick<AppItemV2, 'myAccess'>,
): { develop: boolean; manage: boolean } {
  const p = appPermission(perms, app)
  if (p) return { develop: p.develop, manage: p.manage }
  const m = listed?.myAccess
  return { develop: !!(m?.develop ?? m?.admin), manage: !!(m?.manage ?? m?.admin) }
}

/** 当前用户在该应用的入口权限（站点外壳、首页空状态、评论删除共用）。 */
export function useAppAccess(app: string, listed?: Pick<AppItemV2, 'myAccess'>) {
  return appAccess(usePermissions().data, app, listed)
}
