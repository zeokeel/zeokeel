// 平台页面使用的能力的输入 / 输出类型（规格第 10.4.2、10.13 节）。
// 结构以后端 internal/ 中能力的 inputSchema / outputSchema 为准。

// ---------- 用户（platform.user.*，后端 internal/platform/users.go） ----------

export interface UserDepartment {
  id: string
  name: string
  isPrimary: boolean
  title?: string | null
}

export type UserStatus = 'active' | 'disabled' | (string & {})

export interface PlatformUser {
  id: string
  username: string
  displayName: string
  email: string | null
  phone: string | null
  status: UserStatus
  locale: string
  timezone: string
  managerId: string | null
  isService: boolean
  departments: UserDepartment[]
  createdAt: string
  updatedAt: string
  lastLoginAt: string | null
  /** 仅 platform.user.me 返回。 */
  platformRoles?: string[]
  /** 仅 platform.user.me：主公司与所属公司（ADR-095）。 */
  company?: string
  companies?: string[]
  /** 仅 platform.user.me，且只对分级管理员：管理范围（ADR-096）。 */
  adminScope?: Array<{ id: string; name: string }>
}

export interface UserListInput {
  query?: string
  status?: string
  departmentId?: string
  limit?: number
  cursor?: string
}

export interface UserListOutput {
  items: PlatformUser[]
  nextCursor?: string
}

/** 新建 / 修改用户时的部门分配（只能有一个主部门）。 */
export interface DepartmentAssign {
  id: string
  isPrimary?: boolean
  title?: string | null
}

export interface UserCreateInput {
  username: string
  displayName: string
  email?: string
  phone?: string
  password?: string
  managerId?: string
  departments?: DepartmentAssign[]
  locale?: string
  timezone?: string
}

export interface UserUpdateInput {
  id: string
  displayName?: string
  email?: string | null
  phone?: string | null
  managerId?: string | null
  departments?: DepartmentAssign[]
  locale?: string
  timezone?: string
}

export interface UserStatusOutput {
  id: string
  status: UserStatus
}

// ---------- 组织（platform.org.* / platform.department.*，后端 internal/platform/org.go） ----------

export interface Department {
  id: string
  parentId: string | null
  name: string
  code: string | null
  leaderId: string | null
  sort: number
  status: 'active' | 'archived' | (string & {})
}

export interface OrgMember {
  id: string
  displayName: string
  title?: string
  isPrimary: boolean
}

/** platform.org.tree 中的一项：部门 + 深度（+ 成员）。 */
export interface OrgDepartment extends Department {
  depth: number
  members?: OrgMember[]
  /** 是否为公司（ADR-095）。 */
  isCompany?: boolean
}

// ---------- 公司（platform.company.*，后端 internal/platform/companies.go，ADR-095） ----------

export interface CompanyInfo {
  legalName?: string
  shortName?: string
  taxId?: string
  address?: string
}

/** platform.company.list 的一项。 */
export interface CompanyItem {
  id: string
  name: string
  parentCompanyId?: string | null
  info?: CompanyInfo | null
}

export interface CompanyListOutput {
  items: CompanyItem[]
}

export interface OrgTreeInput {
  rootId?: string
  includeArchived?: boolean
  includeMembers?: boolean
}

export interface OrgTreeOutput {
  departments: OrgDepartment[]
}

export interface OrgSearchOutput {
  users: Array<{ id: string; displayName: string; departments: UserDepartment[] }>
  departments: Department[]
}

export interface DepartmentCreateInput {
  name: string
  parentId?: string
  code?: string
  leaderId?: string
  sort?: number
}

export interface DepartmentUpdateInput {
  id: string
  name?: string
  code?: string | null
  leaderId?: string | null
  sort?: number
}

export interface DepartmentMoveInput {
  id: string
  parentId: string | null
}

export interface DepartmentNode extends OrgDepartment {
  children: DepartmentNode[]
}

/** buildDepartmentTree 把 platform.org.tree 的扁平列表按 parentId 组装为树；父部门不在列表中的作为根。 */
export function buildDepartmentTree(flat: readonly OrgDepartment[]): DepartmentNode[] {
  const nodes = new Map<string, DepartmentNode>()
  for (const d of flat) nodes.set(d.id, { ...d, children: [] })
  const roots: DepartmentNode[] = []
  for (const n of nodes.values()) {
    const parent = n.parentId ? nodes.get(n.parentId) : undefined
    if (parent) parent.children.push(n)
    else roots.push(n)
  }
  const sort = (list: DepartmentNode[]): DepartmentNode[] => {
    list.sort((a, b) => a.sort - b.sort || a.name.localeCompare(b.name))
    for (const n of list) sort(n.children)
    return list
  }
  return sort(roots)
}

// ---------- 用户组（platform.group.*，后端 internal/platform/groups.go） ----------

/** platform.group.list 的一项。 */
export interface GroupItem {
  id: string
  name: string
  description?: string | null
  memberCount: number
  /** 归属部门（ADR-096）：分级管理员只管理归属在其范围内的组。 */
  ownerDeptId?: string | null
}

export interface GroupListInput {
  query?: string
  /** ≤ 200，默认 100。 */
  limit?: number
}

export interface GroupListOutput {
  items: GroupItem[]
}

export interface GroupMember {
  id: string
  displayName: string
  username?: string
  status?: string
}

/** platform.group.get 的输出。 */
export interface GroupDetail extends Omit<GroupItem, 'memberCount'> {
  memberCount?: number
  members: GroupMember[]
}

// ---------- 通知（platform.notification.*，后端 internal/platform/notifications.go） ----------

/** sla：时限预警与超时（ADR-091）；agent_task：助理任务结果；agent_waiting：助理在等你（ADR-244）。 */
export type NotificationKind = 'approval' | 'mention' | 'automation' | 'system' | 'sla' | 'agent_task' | 'agent_waiting'

/** 平台页面链接的页面名（ADR-245）。 */
export type NotificationPage =
  | 'assistant'
  | 'assistant_files'
  | 'assistant_routines'
  | 'confirm'
  | 'todo'
  | 'me_usage'
  | 'me_tokens'
  | 'admin_billing'
  | 'admin_handover'
  | 'admin_clients'
  | 'admin_connectors'

/**
 * 通知链接（第 4.5.5 节）：应用链接 `{app, object?, id?}`（审批通知的 object 为 "approval"、id 为审批实例 ID），
 * 或平台页面链接 `{page, conversation?, task?, id?, tab?}`（ADR-245）。
 */
export interface NotificationLink {
  app?: string
  object?: string
  id?: string
  page?: NotificationPage | (string & {})
  conversation?: string
  task?: string
  tab?: string
}

export interface NotificationItem {
  id: string
  appKey: string | null
  kind: NotificationKind
  title: string
  body: string | null
  link: NotificationLink | null
  readAt: string | null
  createdAt: string
  /** v2：通知所属环境（测试版通知的链接指向 /t/<key>，第 12.12.3 节）；旧后端省略。 */
  env?: 'prod' | 'test'
}

export interface NotificationListInput {
  unreadOnly?: boolean
  /** 同 unreadOnly（ADR-093）。 */
  unread?: boolean
  kind?: NotificationKind
  app?: string
  limit?: number
  cursor?: string
}

export interface NotificationListOutput {
  items: NotificationItem[]
  unreadCount: number
  nextCursor?: string
}

/** ids 与 all 二选一。 */
export type NotificationMarkReadInput = { ids: string[] } | { all: true }

export interface NotificationMarkReadOutput {
  updated: number
}

// ---------- 站点设置（platform.settings.*，后端 internal/platform/settings.go） ----------

export interface SettingsGetOutput {
  /** 键 → 值（任意 JSON）；密钥类设置的值为 "***"。 */
  settings: Record<string, unknown>
}

export interface SettingsUpdateInput {
  key: string
  value: unknown
}

export interface SettingsUpdateOutput {
  key: string
  value: unknown
}

// ---------- 应用（platform.app.*，后端 internal/platform/apps.go；第 10.13 节） ----------

export type AppStatus = 'provisioning' | 'active' | 'disabled' | 'deleting' | 'deleted'

/** platform.app.list 的一项与 platform.app.get 的输出。 */
export interface AppItem {
  key: string
  name: string
  status: AppStatus | (string & {})
  createdAt?: string
  createdBy?: string
  deletedAt?: string
  /** 负责人人数（仅平台管理员 / 审计员可见，ADR-235）。 */
  ownerCount?: number
}

export interface AppListOutput {
  items: AppItem[]
}

/** platform.app.create 的输入：template 为内置模板名（第 6.19.1 节），省略时为空白应用。 */
export interface AppCreateInput {
  key: string
  name: string
  template?: string
}

/** platform.app.create / delete 的输出：入队的任务（建库 / 删除）。 */
export interface AppJobOutput {
  key: string
  status: string
  jobId: string
}

/**
 * platform.app.export 任务（platform.job.get）的结果：fileId 为 <应用 key>/<文件 ID>（v2 导出包 .zeokeel.tar.zst，含数据与附件），
 * sha256 为该文件的哈希；content 为只含 DSL 的 v1 兼容包正文（≤ 900 KiB 时）。
 */
export interface AppExportJobResult {
  format: string
  versionNo: number
  bytes: number
  fileId?: string
  sha256?: string
  content?: string
}

/** platform.app.import 的输入：fileId（已上传的导出文件）与 content（导出包文本，≤ 10 MiB）必须且只能给出一个。 */
export interface AppImportInput {
  key: string
  name: string
  fileId?: string
  content?: string
}

/** platform.user.lookup：按 ID 批量取显示名（≤ 200 个，任何已登录用户；不存在的 ID 不返回）。 */
export interface UserLookupInput {
  ids: string[]
}

export interface UserLookupItem {
  id: string
  displayName: string
  status: 'active' | 'disabled' | 'pending'
}

export interface UserLookupOutput {
  items: UserLookupItem[]
}

/** platform.app.export / import（job）的输出。 */
export interface AppExportOutput {
  jobId: string
  status: 'queued'
}

// ---------- DSL 发布与迁移（<app>.dsl.* / <app>.migration.*） ----------

export type Risk = 'low' | 'medium' | 'high' | 'critical'

/** 资源级差异（后端 schema.ResourceChange）。 */
export interface ResourceChange {
  change: 'added' | 'removed' | 'modified'
  kind: string
  name: string
  id: string
}

export type MigrationPhase = 'preflight' | 'expand' | 'online' | 'switch' | 'backfill' | 'contract' | (string & {})

/** 计划中的一步（后端 plan.Step，只列界面用到的键）。 */
export interface PlanStep {
  seq: number
  phase: MigrationPhase
  kind: string
  table?: string
  statements: string[]
  supported: boolean
}

/** 迁移计划（后端 plan.Plan，只列界面用到的键）。 */
export interface MigrationPlan {
  app: string
  risk: Risk
  steps: PlanStep[]
  notes: string[] | null
  blocked: string[] | null
}

/** <app>.dsl.draft.plan 的输出（后端 schema.PlanResult）。 */
export interface DraftPlanOutput {
  risk: Risk
  /** 面向业务用户的一句话摘要（变更数量与对已有数据的影响，ADR-040）；旧后端没有该字段。 */
  summary?: string
  /** 技术说明（迁移步骤与 SQL），界面默认折叠。 */
  text: string
  executable: boolean
  changes: ResourceChange[] | null
  plan: MigrationPlan | null
  contentHash: string
}

/** <app>.dsl.publish 的输入：contentHash 取自 draft.plan 的输出，指定时草稿内容必须未变（后端 schema/specs.go）。 */
export interface PublishInput {
  contentHash?: string
}

/** <app>.dsl.publish 的输出（后端 schema.PublishResult；经确认执行后保留 migrationId 与 status）。 */
export interface PublishOutput {
  migrationId: string
  status: string
  risk?: Risk
  planText?: string
  /** 面向业务用户的发布摘要（ADR-040）。 */
  summary?: string
}

export type MigrationStatus = 'approved' | 'running' | 'paused' | 'failed' | 'completed' | 'aborted' | (string & {})

export type StepStatus = 'pending' | 'running' | 'done' | 'failed' | 'skipped'

/** 备份、回填步骤的进度：已处理行数、表总行数（估计，可能缺失；条件回填的 rows 可能小于 total）、是否完成。 */
export interface MigrationStepProgress {
  rows: number
  total?: number
  done: boolean
}

/** 迁移步骤（后端 schema.Step，第 10.4.2 节）；progress 只在备份、回填步骤非空。 */
export interface MigrationStep {
  seq: number
  phase: MigrationPhase
  kind: string
  status: StepStatus
  attempts: number
  lastError?: string | null
  statements?: string[]
  progress?: MigrationStepProgress | null
  startedAt?: string | null
  finishedAt?: string | null
}

/**
 * <app>.migration.get / resume / abort 的输出（后端 schema.Migration）；migration.list 的项为同一结构但不含 steps。
 */
export interface Migration {
  id: string
  kind: string
  status: MigrationStatus
  risk: Risk
  planText: string
  phase?: MigrationPhase | null
  error?: string | null
  fromVersionNo?: number | null
  toVersionNo?: number | null
  fromSnapshotNo?: number
  toSnapshotNo?: number | null
  /** 被哪些对象阻止（JSON）。 */
  blockedBy?: unknown
  createdBy?: string
  createdAt: string
  startedAt?: string | null
  finishedAt?: string | null
  steps?: MigrationStep[]
}

/** <app>.migration.list 的输出。 */
export interface MigrationListOutput {
  items: Migration[]
}

const TERMINAL_MIGRATION = new Set(['completed', 'aborted'])

/** 迁移是否已结束（completed / aborted；failed、paused 可续跑，不算结束）。 */
export function isMigrationTerminal(status: string): boolean {
  return TERMINAL_MIGRATION.has(status)
}

/** 步骤完成度：done 与 skipped 计为完成；没有步骤时为 100%。 */
export function migrationProgress(steps: readonly MigrationStep[]): { done: number; total: number; percent: number } {
  const done = steps.filter((s) => s.status === 'done' || s.status === 'skipped').length
  const total = steps.length
  return { done, total, percent: total === 0 ? 100 : Math.floor((done / total) * 100) }
}

/** 回填 / 备份步骤的进度（rows、total?、done）；不是此结构时返回 undefined。 */
export function stepBackfill(step: MigrationStep): MigrationStepProgress | undefined {
  const p = step.progress as Record<string, unknown> | null | undefined
  if (!p || typeof p.rows !== 'number') return undefined
  const out: MigrationStepProgress = { rows: p.rows, done: p.done === true }
  if (typeof p.total === 'number') out.total = p.total
  return out
}

// ---------- 审批（<app>.approval.*，第 11.5 节；后端 internal/workflow/caps.go） ----------

export type ApprovalStatus = 'running' | 'approved' | 'approved_failed' | 'rejected' | 'withdrawn' | 'suspended'
export type ApprovalTaskStatus =
  | 'pending'
  | 'approved'
  | 'rejected'
  | 'transferred'
  | 'cancelled'
  /** v3：被退回作废（退回到更早的节点后，中间节点的记录保留在历史中，ADR-074）。 */
  | 'superseded'
  /** v3：本人把审批退回到更早的节点。 */
  | 'returned'
  /** v3：抄送已读。 */
  | 'read'

/** 审批任务（list_tasks 的一项；approval.get 的 tasks 不含实例字段 approval / title / initiatorId / objectId / recordId）。 */
export interface ApprovalTaskItem {
  taskId: string
  instanceId: string
  step?: string
  status: ApprovalTaskStatus | (string & {})
  assigneeId?: string
  /** v2：测试环境中原审批人不是测试环境成员、任务改派给发起人（assigneeId）时为原审批人 ID；否则为 null 或缺省。界面显示 "代 XXX 审批（测试版）"。 */
  substitutedFor?: string | null
  /** 审批意见。 */
  comment?: string
  createdAt?: string
  /** 作出决定（同意、拒绝、转交）的时间；未决定为 null。 */
  decidedAt?: string | null
  /** DSL 中 Approval 的 metadata.name。 */
  approval?: string
  /** 发起时冻结的审批目的标题（流转或能力的标题）。 */
  title?: string
  initiatorId?: string
  /** 关联对象的稳定 ID（obj_…）。 */
  objectId?: string | null
  recordId?: string | null
  /** v3：approve 为审批待办（缺省），cc 为抄送（只通知，无需处理，ADR-073）。 */
  kind?: 'approve' | 'cc'
  /** v3：并行步骤中的分支名。 */
  branch?: string | null
  /** v3：委托代审时为原审批人 ID（assigneeId 为受托人，ADR-075）。 */
  delegatedFrom?: string | null
  /** v3：审批人同意时填写的字段值。 */
  fieldValues?: Record<string, unknown> | null
  /** v3：抄送已读时间。 */
  readAt?: string | null /** v3：被退回而作废（状态保留原值，界面列入"退回前的审批"）。 */
  superseded?: boolean
}

/** <app>.approval.list_tasks 的输入：status 默认 pending（待办），done 为已处理。 */
export interface ApprovalListTasksInput {
  status?: 'pending' | 'done'
  /** 对象稳定 ID。 */
  objectId?: string
  limit?: number
  /** 上一页返回的 nextCursor（游标与过滤条件绑定）。 */
  cursor?: string
  /** v3：cc 为抄送我的；缺省为审批待办。 */
  kind?: 'approve' | 'cc'
  /** v3：我委托出去、由受托人处理的待办。 */
  delegated?: boolean
}

/** 审批列表的游标分页输出（与 query 的游标一致）。 */
export interface ApprovalPage<T> {
  items: T[]
  hasMore: boolean
  nextCursor?: string
}

export type ApprovalListTasksOutput = ApprovalPage<ApprovalTaskItem>

/** 审批实例（list_instances 的一项与 approval.get 的 instance）。 */
export interface ApprovalInstanceItem {
  id: string
  approval?: string
  title?: string
  status: ApprovalStatus | (string & {})
  currentStep?: string | null
  initiatorId?: string
  objectId?: string | null
  recordId?: string | null
  createdAt?: string
  finishedAt?: string | null
}

/** list_instances 的 role：我发起的（默认）、我参与的、全部（应用管理员）。 */
export interface ApprovalListInstancesInput {
  role?: 'initiated' | 'involved' | 'all'
  status?: ApprovalStatus
  /** 对象稳定 ID。 */
  objectId?: string
  /** 记录 ID（需同时给出 objectId）。 */
  recordId?: string
  limit?: number
  cursor?: string
}

export type ApprovalListInstancesOutput = ApprovalPage<ApprovalInstanceItem>

export type ApprovalStepStatus = 'pending' | 'active' | 'done' | 'rejected' | 'skipped'

/** 审批人描述：定义中的审批人项（user 的值为用户 ID，managerOf / departmentLeaderOf / expr 的值为 CEL）。 */
export interface ApprovalAssigneeSpec {
  /** v3 新增 managerChain（逐级上级）、leaderChain（逐级部门负责人）、departmentLeader、position（岗位）、roleInDepartment（部门内角色）（ADR-072）。 */
  kind:
    | 'user'
    | 'role'
    | 'managerOf'
    | 'departmentLeaderOf'
    | 'field'
    | 'expr'
    | 'managerChain'
    | 'leaderChain'
    | 'departmentLeader'
    | 'position'
    | 'roleInDepartment'
    | (string & {})
  value: string
}

/** v3：步骤内的并行分支（ADR-073）。 */
export interface ApprovalBranchDef {
  name: string
  title?: string
  mode: 'single' | 'all' | 'any'
  status: ApprovalStepStatus
  assignees: ApprovalAssigneeSpec[]
}

/** approval.get 的步骤：实例启动时 DSL 版本中的步骤与加签插入的临时步骤，按执行顺序。 */
export interface ApprovalStepDef {
  name: string
  title?: string
  mode: 'single' | 'all' | 'any'
  /** 步骤有 when 条件。 */
  conditional?: boolean
  /** 加签插入的临时步骤。 */
  inserted?: boolean
  assignees: ApprovalAssigneeSpec[]
  status: ApprovalStepStatus
  /** v3：链式审批人展开的子节点（名字为 <chainOf>#<chainLevel>，ADR-072）；缺省时按名字中的 # 推断。 */
  chainOf?: string
  chainLevel?: number
  /** v3：并行分支与汇合方式（全部分支通过 / 任一分支通过）。 */
  parallel?: ApprovalBranchDef[]
  join?: 'all' | 'any'
  /** v3：抄送人与抄送时机。 */
  cc?: ApprovalAssigneeSpec[]
  ccOn?: 'enter' | 'approved' | 'finished'
  /** v3：该步审批人可填写的字段与其中必填的字段。 */
  editableFields?: string[]
  approverRequired?: string[]
}

/** v3：可退回的节点（step 为步骤名，initiator 表示退回给发起人修改，ADR-074）。 */
export interface ApprovalReturnTarget {
  step: string
  title?: string
}

/** v3：退回历史。 */
export interface ApprovalReturnRecord {
  at: string
  by: string
  fromStep: string
  toStep: string
  comment?: string
}

/** <app>.approval.get 的输出：实例、步骤、全部任务（含意见）与关联记录摘要（第 11.5.2 节第 10 条；字段名 → 值）。 */
export interface ApprovalDetail {
  instance: ApprovalInstanceItem
  steps?: ApprovalStepDef[]
  tasks: ApprovalTaskItem[]
  record?: Record<string, unknown> | null
  /** v3：当前用户的待办可退回到的已完成节点；缺省或空表示不能退回。 */
  returnTargets?: ApprovalReturnTarget[]
  /** v3：当前用户待办所在步骤可填写字段的局部 JSON Schema（required 为必填项）。 */
  fieldSchema?: Record<string, unknown> | null
  returns?: ApprovalReturnRecord[]
}

/** <app>.approval.decide 的输入（第 11.5.2 节第 3 条）。 */
export interface ApprovalDecideInput {
  taskId: string
  decision: 'approve' | 'reject'
  comment?: string
  /** v3：审批人填写的字段（只允许该步 editableFields 中的字段）。 */
  fieldValues?: Record<string, unknown>
}

/** v3：<app>.approval.return_to 的输入：退回到已完成的节点或发起人（step = "initiator"）。 */
export interface ApprovalReturnToInput {
  taskId: string
  step: string
  comment?: string
}

/** <app>.approval.withdraw 的输入：实例 ID。 */
export interface ApprovalWithdrawInput {
  id: string
}

/** decide / withdraw / transfer / add_signer / reassign 的输出：实例的新状态。 */
export interface ApprovalStatusOutput {
  status: string
}

/** 详情页使用的视图：步骤取自 approval.get 的 steps（没有时由任务推出），当前用户可执行的操作。 */
export interface ApprovalView extends ApprovalInstanceItem {
  steps: Array<{ name: string; status: ApprovalStepStatus } & Partial<Omit<ApprovalStepDef, 'name' | 'status'>>>
  tasks: ApprovalTaskItem[]
  record: Record<string, unknown> | null
  /** 当前用户在本实例上的待办任务。 */
  myTaskId?: string
  /** 发起人在任何审批人作出决定之前可撤回（第 11.5.2 节第 6 条；allowWithdraw 由后端判定）。 */
  canWithdraw: boolean
  /** v3：本人待办可退回到的节点（approval.get 的 returnTargets）。 */
  returnTargets?: ApprovalReturnTarget[]
  /** v3：本人待办可填写字段的局部 schema。 */
  fieldSchema?: Record<string, unknown>
  /** v3：本人待办是代谁审批（委托，ADR-075）。 */
  myDelegatedFrom?: string
  /** v3：退回历史。 */
  returns?: ApprovalReturnRecord[]
}

/** approvalView 把 approval.get 的输出转换为详情页视图。 */
export function approvalView(d: ApprovalDetail, userId: string): ApprovalView {
  const running = d.instance.status === 'running'
  const order: string[] = []
  const byStep = new Map<string, ApprovalTaskItem[]>()
  for (const t of d.tasks) {
    const step = t.step ?? ''
    if (!byStep.has(step)) {
      byStep.set(step, [])
      order.push(step)
    }
    byStep.get(step)?.push(t)
  }
  const derived = order.map((name) => {
    const ts = byStep.get(name) ?? []
    let status: ApprovalStepStatus = 'pending'
    if (ts.some((t) => t.status === 'rejected')) status = 'rejected'
    else if (running && name === d.instance.currentStep) status = 'active'
    else if (ts.some((t) => t.status === 'approved') && !ts.some((t) => t.status === 'pending' && t.kind !== 'cc'))
      status = 'done'
    return { name, status }
  })
  const steps = d.steps ? d.steps.map((s) => ({ ...s })) : derived
  const mine = running
    ? d.tasks.find((t) => t.assigneeId === userId && t.status === 'pending' && t.kind !== 'cc')
    : undefined
  const decided = d.tasks.some((t) => t.status === 'approved' || t.status === 'rejected')
  const v: ApprovalView = {
    ...d.instance,
    steps,
    tasks: d.tasks,
    record: d.record ?? null,
    canWithdraw: running && d.instance.initiatorId === userId && !decided,
  }
  if (d.returns?.length) v.returns = d.returns
  if (mine) {
    v.myTaskId = mine.taskId
    if (mine.delegatedFrom) v.myDelegatedFrom = mine.delegatedFrom
    if (d.returnTargets?.length) v.returnTargets = d.returnTargets
    if (d.fieldSchema) v.fieldSchema = d.fieldSchema
  }
  return v
}

// ---------- 记录变更历史（<app>.<obj>.history，第 7.9 节；后端 internal/data/history_cap.go） ----------

export interface RecordHistoryEntry {
  id: string
  at: string
  actor_id: string
  /** 经 OAuth 客户端修改时的客户端 ID。 */
  client_id?: string
  /** create / update / transition / delete / restore 等。 */
  action: string
  /** action = transition 时的流转名。 */
  transition?: string
  /** 字段名 → [旧值, 新值]；按当前用户字段读权限过滤，敏感字段为掩码（第 7.9 节）。 */
  changes: Record<string, [unknown, unknown]>
}

export interface RecordHistoryInput {
  id: string
  limit?: number
  cursor?: string
}

export interface RecordHistoryOutput {
  items: RecordHistoryEntry[]
  hasMore: boolean
  nextCursor?: string
}

export interface RecordHistoryChange {
  field: string
  old: unknown
  new: unknown
}

/** historyChanges 把一条历史的 changes 转为按字段的列表。 */
export function historyChanges(h: RecordHistoryEntry): RecordHistoryChange[] {
  return Object.entries(h.changes ?? {}).map(([field, pair]) => ({
    field,
    old: Array.isArray(pair) ? pair[0] : undefined,
    new: Array.isArray(pair) ? pair[1] : undefined,
  }))
}

/** platform.deployment.info 的输出（ADR-097）：本部署的环境标识与颜色（预设色名或 #RRGGBB），未设置时为空串。 */
export interface DeploymentInfo {
  envLabel: string
  envColor: string
  /** 站点地址 server.public_url（无末尾斜杠，ADR-105）；旧后端缺失或为空串时界面取当前页面的 origin。 */
  publicUrl?: string
}
