/** 应用卡片上的阶段（第 12.11.2 节）：构建中 / 待发布（测试版有未发布变更）/ 已上线；另有创建中、停用。 */
export type AppStage = 'provisioning' | 'building' | 'pending' | 'live' | 'disabled'

export interface AppStageInput {
  status: string
  launchedAt?: string | null
  hasDraft?: boolean
  /** v2 字段；没有时视为 v1 后端（没有构建中的概念）。 */
  myAccess?: unknown
}

export function appStage(a: AppStageInput): AppStage {
  if (a.status === 'provisioning') return 'provisioning'
  if (a.status === 'disabled' || a.status === 'deleting' || a.status === 'deleted') return 'disabled'
  if (a.myAccess !== undefined && !a.launchedAt) return 'building'
  return a.hasDraft ? 'pending' : 'live'
}
