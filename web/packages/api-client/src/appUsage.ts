// 应用使用情况（platform.app.usage，ADR-291）与登录设备（platform.me.session.* / platform.user.session.*，ADR-292）。

export type AppUsageSection = 'activity' | 'roles' | 'approvals' | 'data' | 'assistant' | 'errors'

export interface AppUsageActivity {
  active7: number
  active30: number
  prevActive7: number
  daily: { date: string; users: number; calls: number }[]
}

export interface AppUsageRole {
  id: string
  name?: string
  title: string
  level: 'owner' | 'developer' | 'biz_admin' | 'business'
  members: number
}

export interface AppUsageApproval {
  title: string
  assignee: string
  since: string
  dueAt?: string
  overdue: boolean
  refId?: string
  link?: Record<string, unknown>
}

export interface AppUsageObject {
  name: string
  title: string
  total: number
  new7: number
  new30: number
  daily: { date: string; count: number }[]
}

export interface AppUsageError {
  capability: string
  title: string
  code: string
  kind: 'system' | 'user'
  count: number
  lastAt: string
}

export interface AppUsageOutput {
  app: string
  generatedAt: string
  /** 本人可见的部分：应用负责人 / 平台管理员全部；业务管理员 activity/roles/approvals/data；开发者 activity/assistant/errors。 */
  sections: AppUsageSection[]
  activity?: AppUsageActivity
  roles?: AppUsageRole[]
  approvals?: { open: number; overdue: number; oldest: AppUsageApproval[] }
  data?: { new30: number; objects: AppUsageObject[] }
  assistant?: {
    calls30: number
    failed30: number
    failureRate: number
    users30: number
    daily: { date: string; calls: number; failed: number }[]
  }
  errors?: { count7: number; items: AppUsageError[] }
}

/** 一个登录会话（id 是对外句柄，不是会话 cookie）。 */
export interface LoginSession {
  id: string
  /** 仅 platform.me.session.list：是否为当前这台设备。 */
  current?: boolean
  browser: string
  os: string
  deviceType: 'desktop' | 'mobile' | 'tablet' | 'app'
  ip?: string
  ipKind: 'private' | 'public' | 'unknown'
  createdAt: string
  lastSeenAt: string
  authMethods: string[]
}

export interface LoginSessionListOutput {
  items: LoginSession[]
}
