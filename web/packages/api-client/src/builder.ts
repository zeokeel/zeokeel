// 应用构建（v2）使用的能力输入输出：新建向导、模板库、构建工作室、测试版（规格第 5.17、6.19、6.20、10.13、14.6–14.8 节）。
// 结构取自后端：internal/schema（draft_edit.go、specs.go）、internal/schema/testenv（info.go）、
// internal/platform（apps.go、templates.go）。以 Go 的 inputSchema / outputSchema 为准。

import type { DslDiagnostic } from './dsl-draft.ts'
import type { TemplateItem, TestEnvStatus } from './workbench.ts'

// ---- 应用 key ----

/** 应用 key 的保留名（第 00 章 "保留名"）。 */
export const RESERVED_APP_KEYS: ReadonlySet<string> = new Set([
  'platform',
  'zeokeel',
  'public',
  'pg',
  'sys',
  'app',
  'admin',
  'sql',
  'bi',
])

const APP_KEY = /^[a-z][a-z0-9]{1,23}$/

/** 即时校验应用 key（第 14.6 节第 ① 步）：重复由 platform.app.create 返回 conflict 判定。 */
export function appKeyProblem(key: string): 'required' | 'format' | 'reserved' | undefined {
  if (key === '') return 'required'
  if (!APP_KEY.test(key)) return 'format'
  if (RESERVED_APP_KEYS.has(key)) return 'reserved'
  return undefined
}

/** 资源文本的哈希（sha256 十六进制，与后端 schema.TextHash 相同）。 */
export async function sha256Hex(text: string): Promise<string> {
  const buf = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text))
  return [...new Uint8Array(buf)].map((b) => b.toString(16).padStart(2, '0')).join('')
}

// ---- 平台：应用生命周期 ----

/** platform.app.create 的输入（v2，第 6.19.1 节）。 */
export interface AppCreateV2Input {
  key: string
  name: string
  template?: string
  description?: string
  /** draft：正式版只发布空白应用，模板内容成为草稿（构建中）。 */
  stage?: 'published' | 'draft'
  testEnv?: boolean
  /** 向导经 AI 生成应用时传 ai。 */
  origin?: 'ai'
}

export interface AppCreateOutput {
  key: string
  status: string
  jobId: string
  testEnvStatus: string
}

/** platform.app.discard 的输出。 */
export interface AppJobStatus {
  key: string
  status: string
  jobId: string
}

// ---- 平台：模板库 ----

/** 第 14.8.1 节分类表的显示顺序。 */
export const templateCategoryOrder = [
  'sales',
  'admin',
  'finance',
  'procurement',
  'hr',
  'it',
  'project',
  'quality',
] as const

export interface TemplateNamed {
  name: string
  title: string
}

/** platform.template.get 的 scopeDetail。 */
export interface TemplateScopeDetail {
  objects: Array<TemplateNamed & { fields: number }>
  roles: Array<TemplateNamed & { summary: string }>
  approvals: TemplateNamed[]
  workflows: TemplateNamed[]
  forms: TemplateNamed[]
  views: Array<TemplateNamed & { type: string }>
}

/** platform.template.get 的输出。 */
export interface TemplateDetail extends TemplateItem {
  description: string
  hasSamples: boolean
  /** 模板 DSL（多文档 YAML），供对象关系图预览。 */
  sources: string
  scopeDetail: TemplateScopeDetail
}

// ---- 应用：DSL 草稿（v2） ----

/** <app>.dsl.draft.save 的输入（v2）：source（整份）与 resources / remove（按资源）二选一。 */
export interface DraftSaveV2Input {
  source?: string
  resources?: string[]
  /** 资源稳定 ID 或 "<Kind>/<name>"。 */
  remove?: string[]
  /** 与当前草稿（无草稿时为发布版本）的 contentHash 不一致时返回 conflict，不保存。 */
  ifContentHash?: string
}

/** <app>.dsl.draft.revert 的输入（第 5.17 节）。输出与 draft.save 相同。 */
export interface DraftRevertInput {
  resources: string[]
  ifContentHash?: string
}

/** 候选（draft.validate / plan 的可选输入）：基线叠加 sources、去掉 remove。 */
export interface DraftCandidateInput {
  sources?: string[]
  remove?: string[]
}

/** 候选中的一个资源级变更。 */
export interface CandidateChange {
  change: 'added' | 'modified' | 'removed'
  kind: string
  name: string
  id: string
  title?: string
  before?: string
  after?: string
  afterHash?: string
  /** "<Kind>/<name>"。 */
  requires: string[]
}

export interface DraftCandidate {
  baseContentHash: string
  contentHash: string
  changes: CandidateChange[]
}

/** <app>.dsl.draft.validate 的输出（v2：带候选时另有 candidate）。 */
export interface DraftValidateV2Output {
  valid: boolean
  diagnostics: DslDiagnostic[] | null
  candidate?: DraftCandidate
}

// ---- 应用：测试版（第 6.20.9 节） ----

export interface TestEnvBlockedReason {
  object?: string
  field?: string
  reason: string
}

/** <app>.testenv.get 的输出。 */
export interface TestEnvInfo {
  status: TestEnvStatus
  versionNo?: number
  contentHash?: string
  draftHash?: string
  inSync: boolean
  lastSyncAt?: string
  lastError?: string
  blockedBy?: TestEnvBlockedReason[]
  members: number
  usage: { mutations7d: number }
  /** 对象名 → 估计行数。 */
  records: Record<string, number>
  interceptedEffects: number
  /** 本实例最近一次注册测试版能力的问题简述（整体失败或有能力被丢弃，ADR-468）。 */
  loadError?: string
  /** 因定义无效被丢弃、未注册的测试版能力及原因。 */
  capabilityErrors?: CapabilityLoadIssue[]
}

/** 一个因定义无效被丢弃、未注册的能力（testenv.get 的 capabilityErrors、dsl.load_status 的 dropped，ADR-468）。 */
export interface CapabilityLoadIssue {
  capability: string
  /** 能力标题；界面显示它而不是能力 ID（第 12.10.6 节）。 */
  title?: string
  reason: string
}

/** <app>.testenv.sync / reset / clear / seed 的输出。 */
export interface TestEnvJob {
  jobId: string
  status: string
}

/** <app>.testenv.seed 的输入（第 6.20.5 节）。 */
export interface TestEnvSeedInput {
  objects?: string[]
  perObject?: number
  runAutomations?: boolean
}

/** 被拦截的外部副作用（intercepted_effect）。 */
export interface TestEnvEffect {
  id: string
  at: string
  /** webhook | http | mcp | email | channel | cross_app_call | platform_call */
  kind: string
  source: string
  target: string
  summary: unknown
  recordIds?: string[]
  flowInstanceId?: string
}

export interface TestEnvEffectsOutput {
  items: TestEnvEffect[]
  hasMore: boolean
  nextCursor?: string
}

// ---- 应用：角色绑定 ----

/** <app>.role.bind 的输入（后端 authz/roles.go）。 */
export interface RoleBindInput {
  role: string
  subjectType: 'user' | 'group' | 'department'
  subjectId: string
  includeSubDepartments?: boolean
  /** v3：按部门授予的角色负责的部门（ADR-071）。 */
  scopeDepartmentId?: string
  scopeIncludeChildren?: boolean
}

// ---- 平台：AI 构建助手状态 ----

/** platform.assistant.status 的输出（任何已登录用户）：工作台据此决定是否以 "描述需求" 为主（第 12.11.2 节）。 */
export interface PlatformAssistantStatus {
  configured: boolean
}
