// 岗位与职级、汇报线、分管领导、审批委托、离职交接与 LDAP 组织同步（规格第 9 章、第 10.13 节，ADR-070、075、076、078）。
// 能力：platform.position.*、platform.user.set_positions、platform.delegate.*、platform.user.handover、platform.handover.*。
// 已有类型（PlatformUser、OrgDepartment、DepartmentUpdateInput、LdapConfig、IdpSyncConfig）以交叉类型扩展，不改原定义。

import type { IdpSyncConfig, LdapConfig } from './admin.ts'
import type { DepartmentUpdateInput, OrgDepartment, PlatformUser } from './platform.ts'

// ---------- 岗位与职级 ----------

export type PositionStatus = 'active' | 'archived'

/** platform.position.list 的一项。level 为职级（数字越大越高）。 */
export interface Position {
  id: string
  code: string
  name: string
  level: number
  status: PositionStatus | (string & {})
  /** 任该岗位的在职人数。 */
  holderCount?: number
}

export interface PositionListOutput {
  items: Position[]
}

export interface PositionCreateInput {
  code: string
  name: string
  level: number
}

export interface PositionUpdateInput {
  id: string
  code?: string
  name?: string
  level?: number
}

/** 用户担任的岗位（platform.user.get / list 的 positions）。 */
export interface UserPosition {
  positionId: string
  code: string
  name: string
  level: number
  departmentId?: string | null
  isPrimary: boolean
}

/** platform.user.set_positions 的输入：整体替换；至多一个主岗位（职级取主岗位）。 */
export interface UserSetPositionsInput {
  userId: string
  positions: Array<{ positionId: string; departmentId?: string; isPrimary: boolean }>
}

/** 带岗位、职级与离职时间的用户。 */
export type OrgUser = PlatformUser & {
  positions?: UserPosition[]
  /** 职级：主岗位的 level。 */
  level?: number
  /** 离职（停用）时间。 */
  leftAt?: string | null
}

/** platform.user.disable 的输出：handoverSuggested 为 true 时建议发起离职交接。 */
export interface UserDisableOutput {
  handoverSuggested?: boolean
}

/** 主岗位；没有标记主岗位时取第一个。 */
export function primaryPosition(ps: readonly UserPosition[] | undefined): UserPosition | undefined {
  return ps?.find((p) => p.isPrimary) ?? ps?.[0]
}

// ---------- 分管领导 ----------

/** 带分管领导的部门。 */
export type OrgDepartmentWithSupervisor = OrgDepartment & { supervisorId?: string | null }

export type DepartmentUpdateWithSupervisor = DepartmentUpdateInput & { supervisorId?: string | null }

// ---------- 审批委托 ----------

/** platform.delegate.list 的一项：userId 在 [startsAt, endsAt) 期间把审批交给 delegateId；apps 为空表示全部应用。 */
export interface ApprovalDelegate {
  id: string
  userId: string
  delegateId: string
  startsAt: string
  endsAt: string
  apps?: string[] | null
  reason?: string | null
  createdBy?: string
  createdAt?: string
}

export interface DelegateListOutput {
  items: ApprovalDelegate[]
}

/** platform.delegate.set 的输入：不给 userId 为本人。 */
/** platform.delegate.set 的输出：warning 为提示（如受托人在该期间也有委托，委托不传递）。 */
export interface DelegateSetOutput {
  id: string
  warning?: string
}

/** platform.delegate.apply 的输出：转交数与不能转交的待办说明。 */
export interface DelegateApplyOutput {
  moved: number
  skipped?: string[]
}

export interface DelegateSetInput {
  userId?: string
  delegateId: string
  startsAt: string
  endsAt: string
  apps?: string[]
  reason?: string
}

export type DelegateState = 'upcoming' | 'active' | 'ended'

/** 委托在 now 时的状态：开始前、生效中、已结束（结束时刻不含）。 */
export function delegateState(d: Pick<ApprovalDelegate, 'startsAt' | 'endsAt'>, now: Date = new Date()): DelegateState {
  const t = now.getTime()
  if (t < new Date(d.startsAt).getTime()) return 'upcoming'
  if (t >= new Date(d.endsAt).getTime()) return 'ended'
  return 'active'
}

// ---------- 离职交接 ----------

/** 交接范围：记录负责人、待办审批、记录分享、应用角色（默认不转移）。 */
export interface HandoverScope {
  owner: boolean
  tasks: boolean
  shares: boolean
  roleBindings: boolean
}

export interface HandoverInput {
  userId: string
  toUserId: string
  scope: HandoverScope
  /** 只处理这些应用；省略为全部。 */
  apps?: string[]
  /** 界面内部标记：true 表示用于比较预览是否过期（不提交给 platform.user.handover）。 */
  preview?: boolean
}

/** 预览中一个应用将转移的内容。staticRefs：流程或角色中写死了该员工、需要管理员手工修改的位置。 */
export interface HandoverPreviewApp {
  app: string
  title?: string
  records: number
  tasks: number
  shares: number
  staticRefs: string[]
}

/** platform.handover.preview {userId, apps?} 的输出。 */
export interface HandoverPreviewOutput {
  apps: HandoverPreviewApp[]
}

export interface HandoverStartOutput {
  id: string
  jobId?: string
}

export type HandoverStatus = 'queued' | 'running' | 'succeeded' | 'failed'

/** 交接结果中一个应用的处理情况。 */
export interface HandoverAppReport {
  app: string
  title?: string
  status: HandoverStatus | (string & {})
  records: { moved: number; total: number }
  tasks: number
  shares: number
  /** 复制给接收人的应用角色数。 */
  roleBindings?: number
  /** 不能转交的待办说明（如接收人就是发起人）。 */
  skippedTasks?: readonly string[]
  staticRefs: readonly string[]
  error?: string
}

/** platform.handover.get / list 的一项。 */
export interface Handover {
  id: string
  fromUser: string
  toUser: string
  scope: HandoverScope
  status: HandoverStatus | (string & {})
  /** 执行交接的后台任务（platform.job.*；失败后可用 platform.job.retry 重试）。 */
  jobId?: string | null
  createdBy?: string | null
  createdAt: string
  finishedAt?: string | null
  report?: { apps: HandoverAppReport[] } | null
}

export interface HandoverListOutput {
  items: Handover[]
}

/** 交接仍在进行（需要继续轮询）。 */
export const handoverRunning = (s: string) => s === 'queued' || s === 'pending' || s === 'running'

/** 合计：转移的记录数（预览为将转移数）、待办数、分享数与需人工处理的引用数。 */
export function handoverTotals(
  apps: ReadonlyArray<{
    records: number | { moved: number }
    tasks: number
    shares: number
    staticRefs: readonly string[]
  }>,
): { records: number; tasks: number; shares: number; manual: number } {
  const out = { records: 0, tasks: 0, shares: 0, manual: 0 }
  for (const a of apps) {
    out.records += typeof a.records === 'number' ? a.records : a.records.moved
    out.tasks += a.tasks
    out.shares += a.shares
    out.manual += a.staticRefs.length
  }
  return out
}

/** 交接结果按应用分组：成功、失败（可重试）、需人工处理（有写死该员工的流程或角色、或有不能转交的待办，成功与否都列出）。 */
export function handoverOutcome<T extends Pick<HandoverAppReport, 'status' | 'staticRefs' | 'skippedTasks'>>(
  apps: readonly T[],
): { succeeded: T[]; failed: T[]; manual: T[] } {
  return {
    succeeded: apps.filter((a) => a.status === 'succeeded' || a.status === 'done'),
    failed: apps.filter((a) => a.status === 'failed'),
    manual: apps.filter((a) => a.staticRefs.length > 0 || (a.skippedTasks?.length ?? 0) > 0),
  }
}

// ---------- LDAP 组织同步（kind = ldap 的 config 与 sync） ----------

/** 部门来源：按用户 DN 的 OU 路径、按 department 属性、按目录中的组。 */
export type LdapDepartmentFrom = 'ou' | 'attribute' | 'group'

export type LdapSyncConfig = LdapConfig & {
  departmentFrom?: LdapDepartmentFrom
  groupFilter?: string
  pageSize?: number
  /** 同步时搜索全部人员的过滤器（不含 {username}）。 */
  syncUserFilter?: string
  /** 目录中的职务 → 岗位编码。 */
  positionMap?: Record<string, string>
  attributes?: LdapConfig['attributes'] & {
    manager?: string
    title?: string
    department?: string
    disabled?: string
    /** OU / 组的负责人属性，默认 managedBy。 */
    leader?: string
  }
}

/** 组织同步设置：离职时交接给上级、上级取自目录的 manager 属性还是主部门负责人。 */
export type IdpSyncSettings = IdpSyncConfig & {
  handoverTo?: 'manager' | 'none'
  managerFrom?: 'explicit' | 'deptLeader'
}
