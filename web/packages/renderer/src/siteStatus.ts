// 应用站点状态（第 12.12.1 节）：决定显示外壳还是状态页；桌面端 SiteShell 与移动端共用。
import { ApiError } from '@zeokeel/api-client'
import type { SiteAppInfo } from './manifest.ts'

export type SiteStatus =
  | 'loading'
  | 'ok'
  | 'unauthenticated'
  | 'forbidden'
  /** 应用不存在（ADR-133）。 */
  | 'not_found'
  | 'not_test_member'
  /** 测试版尚未创建，当前用户是应用管理员：引导去创建。 */
  | 'test_missing'
  /** 测试版不存在（或应用不存在），当前用户不是应用管理员。 */
  | 'test_not_found'
  | 'unlaunched'
  | 'unavailable'
  | 'error'

export interface SiteStatusInput {
  env: 'prod' | 'test'
  loading?: boolean
  error?: unknown
  app?: SiteAppInfo
  /**
   * 当前用户是该应用的负责人或开发者（platform.me.permissions 的 apps[].develop，ADR-232）：
   * 区分 "测试版尚未创建"、允许打开构建中的正式版。不得按角色名判断。
   */
  develop?: boolean
}

/** 应用标识是否合法（平台标识只含小写字母、数字与下划线）：非法标识一律按 "应用不存在" 处理，不请求能力。 */
export function isAppKey(key: string): boolean {
  return /^[a-z0-9_]+$/.test(key)
}

/** 负责人或开发者：权限集 develop；测试版中正以角色视角查看的一定是负责人 / 开发者（第 6.20.3 节）。 */
export function isAppDeveloper(develop: boolean | undefined, actAs?: string): boolean {
  return Boolean(actAs) || develop === true
}

/** 站点状态（第 12.12.1 节）：决定显示外壳还是状态页。 */
export function siteStatus(i: SiteStatusInput): SiteStatus {
  if (i.error) {
    if (!(i.error instanceof ApiError)) return 'error'
    switch (i.error.code) {
      case 'unauthenticated':
        return 'unauthenticated'
      case 'forbidden':
        return i.env === 'test' ? 'not_test_member' : 'forbidden'
      case 'not_found':
        // 能力不存在：正式版是应用不存在；测试版是测试版分区未加载（尚未创建）或应用不存在（ADR-133）
        if (i.env === 'prod') return 'not_found'
        return i.develop ? 'test_missing' : 'test_not_found'
      case 'unavailable':
        return 'unavailable'
      default:
        return 'error'
    }
  }
  if (i.loading || !i.app) return 'loading'
  if (i.env === 'prod' && !i.app.launched && !isAppDeveloper(i.develop, i.app.actAs)) return 'unlaunched'
  return 'ok'
}
