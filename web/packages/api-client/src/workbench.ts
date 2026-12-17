// 工作台与控制台外壳使用的 v2 输出结构（规格第 10.13 节、第 12.11 节）。
// 假设：platform.app.list 的 v2 字段与 platform.template.list 的项按第 10.13 节；hasDraft（是否有未发布草稿）见第 10.13 节。

import type { McpStage } from './admin.ts'
import type { AppItem } from './platform.ts'

/** 当前用户对应用的访问（v2）：正式版成员、测试版成员、应用管理员。 */
export interface AppAccess {
  prod: boolean
  test: boolean
  /** 负责人（向后兼容：旧称应用管理员）。 */
  admin: boolean
  /** 负责人（ADR-232；旧后端缺失时视同 admin）。 */
  owner?: boolean
  /** 负责人或开发者：构建工作室。 */
  develop?: boolean
  /** 负责人或业务管理员：应用设置。 */
  manage?: boolean
}

/** 应用外观（取正式版快照并填入默认值；构建中的应用取草稿）。 */
export interface AppBranding {
  title: string
  icon?: string | null
  logo?: string | null
  primaryColor: string
}

export type TestEnvStatus = 'none' | 'provisioning' | 'ready' | 'syncing' | 'blocked' | 'failed' | 'deleting'

/** platform.app.list / get 的一项（v2 字段在旧后端上缺失而可选；hasDraft 为 v2 后端必填）。 */
export interface AppItemV2 extends AppItem {
  description?: string | null
  /** blank | ai | template:<模板名>。 */
  origin?: string
  launchedAt?: string | null
  /** 有未发布的草稿（"待发布"；后端 appView.HasDraft，必填）。 */
  hasDraft: boolean
  /** 应用最近更新时间：创建、首次发布与草稿保存 / 发布中最晚者（工作台 "我的应用" 排序；旧后端缺失）。 */
  updatedAt?: string
  testEnvStatus?: TestEnvStatus | (string & {})
  myAccess?: AppAccess
  branding?: AppBranding
  /** 正式版的 MCP 接入阶段（Application.spec.mcp.stage，缺省 readonly；ADR-105）；快照未加载或旧后端时缺失。 */
  mcpStage?: McpStage
}

export interface TemplateScope {
  objects: number
  roles: number
  approvals: number
  workflows: number
  views: number
  dashboards: number
}

/** platform.template.list 的一项（第 14.8.1 节）。 */
export interface TemplateItem {
  name: string
  title: string
  summary: string
  category: string
  departments?: string[]
  industries?: string[]
  tags?: string[]
  icon?: string
  color?: string
  complexity?: 'basic' | 'standard' | 'advanced' | (string & {})
  screenshots?: Array<{ file: string; caption?: string }>
  scope?: TemplateScope
  /** 模板包含的对象标题（按 DSL 顺序；旧后端不返回） */
  objectTitles?: string[]
}

export interface TemplateListOutput {
  items: TemplateItem[]
}

/** 个人偏好 recent 的一项（≤ 20 条，第 12.11.2 节）。 */
export interface RecentEntry {
  app: string
  env: 'prod' | 'test'
  object?: string
  id?: string
  title: string
  at: string
}
