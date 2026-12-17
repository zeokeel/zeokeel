// 审批链视图模型（第 12.3.7 节；ADR-072～075）：把 approval.get 的步骤与任务整理成"谁审过、谁在审、谁还没审"，
// 控制台与移动端共用。逐级上级展开的子节点（<step>#k）合并为一个节点、每级一条；并行步骤每个分支一条；
// 被退回作废的任务单独列出；还没生成任务的步骤按审批人规则显示为"等待中"。
import type {
  ApprovalAssigneeSpec,
  ApprovalDetail,
  ApprovalStepDef,
  ApprovalStepStatus,
  ApprovalTaskItem,
} from './platform.ts'

export type FlowPersonState =
  | 'approved'
  | 'rejected'
  | 'pending'
  | 'waiting'
  | 'transferred'
  | 'returned'
  | 'cancelled'
  | 'superseded'
  | 'read'

export interface FlowPerson {
  key: string
  state: FlowPersonState
  /** 已生成任务时的审批人；还没生成任务时为空，按 spec 显示规则。 */
  userId?: string
  spec?: ApprovalAssigneeSpec
  taskId?: string
  comment?: string
  decidedAt?: string | null
  /** 委托代审：原审批人。 */
  delegatedFrom?: string
  /** 测试版代审批：原审批人。 */
  substitutedFor?: string
  /** 当前用户本人。 */
  mine?: boolean
  fieldValues?: Record<string, unknown>
}

export type FlowMode = 'single' | 'all' | 'any'

/** 节点中的一条：普通步骤一条，并行步骤每个分支一条，逐级审批每级一条。 */
export interface FlowLane {
  key: string
  title?: string
  /** 逐级审批的级数（从 1 开始）。 */
  level?: number
  mode: FlowMode
  state: ApprovalStepStatus
  people: FlowPerson[]
}

export interface FlowNode {
  key: string
  title: string
  kind: 'step' | 'parallel' | 'chain'
  state: ApprovalStepStatus
  mode: FlowMode
  /** 并行步骤：全部分支通过 / 任一分支通过。 */
  join?: 'all' | 'any'
  lanes: FlowLane[]
  cc: FlowPerson[]
  ccRules: ApprovalAssigneeSpec[]
  ccOn?: 'enter' | 'approved' | 'finished'
  /** 被退回作废的审批记录。 */
  voided: FlowPerson[]
  editableFields?: string[]
  conditional?: boolean
  inserted?: boolean
}

export interface ApprovalFlow {
  initiator: { userId?: string; at?: string }
  nodes: FlowNode[]
}

const CHAIN_RE = /^(.+)#(\d+)$/

function chainKey(s: ApprovalStepDef): { base: string; level: number } | undefined {
  if (s.chainOf) {
    const m = CHAIN_RE.exec(s.name)
    return { base: s.chainOf, level: s.chainLevel ?? (m ? Number(m[2]) : 1) }
  }
  const m = CHAIN_RE.exec(s.name)
  return m?.[1] && m[2] ? { base: m[1], level: Number(m[2]) } : undefined
}

/** 被退回而作废的任务（后端以 superseded 标记，状态保留原值）。 */
const voidedTask = (t: ApprovalTaskItem) => t.superseded === true || t.status === 'superseded'

function personState(t: ApprovalTaskItem): FlowPersonState {
  if (voidedTask(t)) return 'superseded'
  switch (t.status) {
    case 'approved':
    case 'rejected':
    case 'pending':
    case 'transferred':
    case 'returned':
    case 'cancelled':
    case 'superseded':
    case 'read':
      return t.status as FlowPersonState
    default:
      return 'pending'
  }
}

function person(t: ApprovalTaskItem, userId: string): FlowPerson {
  const p: FlowPerson = { key: t.taskId, taskId: t.taskId, state: personState(t), mine: t.assigneeId === userId }
  if (t.assigneeId) p.userId = t.assigneeId
  if (t.comment) p.comment = t.comment
  if (t.decidedAt) p.decidedAt = t.decidedAt
  if (t.delegatedFrom) p.delegatedFrom = t.delegatedFrom
  if (t.substitutedFor) p.substitutedFor = t.substitutedFor
  if (t.fieldValues && Object.keys(t.fieldValues).length > 0) p.fieldValues = t.fieldValues
  return p
}

const placeholders = (key: string, specs: readonly ApprovalAssigneeSpec[]): FlowPerson[] =>
  specs.map((spec, i) => ({ key: `${key}/rule/${i}`, state: 'waiting' as const, spec }))

/** 一条的审批人：有任务时用任务（作废的除外），没有任务且未开始时按规则显示等待中。 */
function lanePeople(
  key: string,
  tasks: readonly ApprovalTaskItem[],
  specs: readonly ApprovalAssigneeSpec[],
  state: ApprovalStepStatus,
  userId: string,
): FlowPerson[] {
  const live = tasks.filter((t) => !voidedTask(t)).map((t) => person(t, userId))
  if (live.length > 0) return live
  return state === 'pending' ? placeholders(key, specs) : []
}

function mergeState(states: readonly ApprovalStepStatus[]): ApprovalStepStatus {
  if (states.includes('rejected')) return 'rejected'
  if (states.includes('active')) return 'active'
  if (states.length > 0 && states.every((s) => s === 'done' || s === 'skipped')) {
    return states.every((s) => s === 'skipped') ? 'skipped' : 'done'
  }
  if (states.some((s) => s === 'done')) return 'active'
  return 'pending'
}

function derivedSteps(d: ApprovalDetail): ApprovalStepDef[] {
  const running = d.instance.status === 'running'
  const order: string[] = []
  const by = new Map<string, ApprovalTaskItem[]>()
  for (const t of d.tasks) {
    const k = t.step ?? ''
    if (!by.has(k)) {
      by.set(k, [])
      order.push(k)
    }
    by.get(k)?.push(t)
  }
  return order.map((name) => {
    const ts = (by.get(name) ?? []).filter((t) => t.kind !== 'cc')
    let status: ApprovalStepStatus = 'pending'
    if (ts.some((t) => t.status === 'rejected')) status = 'rejected'
    else if (running && name === d.instance.currentStep) status = 'active'
    else if (ts.some((t) => t.status === 'approved') && !ts.some((t) => t.status === 'pending')) status = 'done'
    return { name, mode: 'single', assignees: [], status }
  })
}

/** approvalFlow：approval.get 的输出 → 审批链视图模型（userId 为当前用户，用于标出"我"）。 */
export function approvalFlow(d: ApprovalDetail, userId: string): ApprovalFlow {
  const steps = d.steps ?? derivedSteps(d)
  const byStep = new Map<string, ApprovalTaskItem[]>()
  for (const t of d.tasks) {
    const k = t.step ?? ''
    const list = byStep.get(k) ?? []
    list.push(t)
    byStep.set(k, list)
  }
  const nodes: FlowNode[] = []
  const chains = new Map<string, FlowNode>()
  for (const s of steps) {
    const all = byStep.get(s.name) ?? []
    const approve = all.filter((t) => t.kind !== 'cc')
    const ccTasks = all.filter((t) => t.kind === 'cc').map((t) => person(t, userId))
    const voided = approve.filter(voidedTask).map((t) => person(t, userId))
    const ch = chainKey(s)
    if (ch) {
      const lane: FlowLane = {
        key: s.name,
        level: ch.level,
        mode: s.mode,
        state: s.status,
        people: lanePeople(s.name, approve, s.assignees, s.status, userId),
      }
      if (s.title) lane.title = s.title
      let node = chains.get(ch.base)
      if (!node) {
        node = {
          key: ch.base,
          title: s.title ?? ch.base,
          kind: 'chain',
          state: s.status,
          mode: s.mode,
          lanes: [],
          cc: [],
          ccRules: [],
          voided: [],
        }
        chains.set(ch.base, node)
        nodes.push(node)
      }
      node.lanes.push(lane)
      node.cc.push(...ccTasks)
      node.voided.push(...voided)
      node.state = mergeState(node.lanes.map((l) => l.state))
      continue
    }
    const node: FlowNode = {
      key: s.name,
      title: s.title ?? s.name,
      kind: s.parallel?.length ? 'parallel' : 'step',
      state: s.status,
      mode: s.mode,
      lanes: [],
      cc: ccTasks,
      ccRules: ccTasks.length > 0 ? [] : (s.cc ?? []),
      voided,
    }
    if (s.parallel?.length) {
      node.join = s.join ?? 'all'
      node.lanes = s.parallel.map((b) => {
        const lane: FlowLane = {
          key: b.name,
          mode: b.mode,
          state: b.status,
          people: lanePeople(
            `${s.name}/${b.name}`,
            approve.filter((t) => t.branch === b.name),
            b.assignees,
            b.status,
            userId,
          ),
        }
        if (b.title) lane.title = b.title
        return lane
      })
    } else {
      node.lanes = [
        {
          key: s.name,
          mode: s.mode,
          state: s.status,
          people: lanePeople(s.name, approve, s.assignees, s.status, userId),
        },
      ]
    }
    if (s.ccOn) node.ccOn = s.ccOn
    if (s.editableFields?.length) node.editableFields = s.editableFields
    if (s.conditional) node.conditional = true
    if (s.inserted) node.inserted = true
    nodes.push(node)
  }
  const initiator: ApprovalFlow['initiator'] = {}
  if (d.instance.initiatorId) initiator.userId = d.instance.initiatorId
  if (d.instance.createdAt) initiator.at = d.instance.createdAt
  return { initiator, nodes }
}

/** laneProgress：一条的进度（已同意人数 / 参与人数 / 需要同意的人数）；转交、作废、取消的不计。 */
export function laneProgress(
  mode: FlowMode,
  people: ReadonlyArray<Pick<FlowPerson, 'state'>>,
): { approved: number; total: number; need: number } {
  const counted = people.filter((p) => !['transferred', 'superseded', 'cancelled'].includes(p.state))
  const approved = counted.filter((p) => p.state === 'approved').length
  const total = counted.length
  return { approved, total, need: mode === 'all' ? total : Math.min(1, total) }
}

export interface ReturnTargetView {
  step: string
  title: string
  level?: number
  initiator: boolean
}

/** returnTargetsOf：可退回的节点；逐级审批的子节点带级数，发起人单列（标题由界面给出）。 */
export function returnTargetsOf(d: Pick<ApprovalDetail, 'returnTargets' | 'steps'>): ReturnTargetView[] {
  return (d.returnTargets ?? []).map((r) => {
    if (r.step === 'initiator') return { step: r.step, title: '', initiator: true }
    const def = d.steps?.find((s) => s.name === r.step)
    const out: ReturnTargetView = { step: r.step, title: r.title ?? def?.title ?? r.step, initiator: false }
    const ch = chainKey(def ?? { name: r.step, mode: 'single', assignees: [], status: 'done' })
    if (ch) out.level = ch.level
    return out
  })
}

type FieldSchema = { properties?: Record<string, unknown>; required?: unknown } | Record<string, unknown>

const blank = (v: unknown) => v === undefined || v === null || (typeof v === 'string' && v.trim() === '')

function props(schema: FieldSchema | undefined | null): Record<string, unknown> {
  const p = (schema as { properties?: unknown } | undefined | null)?.properties
  return p && typeof p === 'object' ? (p as Record<string, unknown>) : {}
}

/** missingApproverFields：审批人必须填写但还没填的字段。 */
export function missingApproverFields(
  schema: FieldSchema | undefined | null,
  values: Record<string, unknown>,
): string[] {
  const req = (schema as { required?: unknown } | undefined | null)?.required
  if (!Array.isArray(req)) return []
  const p = props(schema)
  return req.filter((k): k is string => typeof k === 'string' && k in p && blank(values[k]))
}

/** approverFieldsArgs：decide 的 fieldValues（只含 schema 中的字段，空值不提交；没有可提交的值时为 undefined）。 */
export function approverFieldsArgs(
  schema: FieldSchema | undefined | null,
  values: Record<string, unknown>,
): Record<string, unknown> | undefined {
  const p = props(schema)
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(values)) if (k in p && !blank(v)) out[k] = v
  return Object.keys(out).length > 0 ? out : undefined
}
