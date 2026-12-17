// 审批流设计（规格第 5.8 节）：开始 → 步骤（按顺序）→ 结束。
import type { ApprovalResource, ApprovalTypes } from '@zeokeel/schema-types'
import { checkName } from './names.ts'
import type { YamlDoc } from './source.ts'
import { appendItem, getAt, moveItem, removeItem, setAt, uniqueName } from './yamledit.ts'

/** M3 审批人参数（ADR-072）：与 schema-types 生成类型一致。untilLevel 为数字或返回职级的 CEL（审到职级达到该值的人为止）。 */
export type ChainSpec = ApprovalTypes.ManagerChain
export type LeaderChainSpec = ApprovalTypes.LeaderChain
export type DeptRef = ApprovalTypes.DepartmentRef
export type PositionRef = ApprovalTypes.PositionRef
export type RoleInDept = ApprovalTypes.RoleInDepartment

/** 审批人项：恰好一个键。 */
export type Assignee = ApprovalTypes.Assignee

export type ApprovalMode = 'single' | 'all' | 'any'

/** 步骤内的并行分支（ADR-073）。 */
export interface ApprovalBranch {
  name: string
  title?: string
  when?: string
  assignees: Assignee[]
  mode?: ApprovalMode
}

export type CCOn = 'enter' | 'approved' | 'finished'

/** 审批步骤：assignees 与 parallel 二选一；cc 抄送；editableFields 审批人可填写的字段。 */
export type ApprovalStep = Omit<
  ApprovalTypes.ApprovalStep,
  'assignees' | 'parallel' | 'join' | 'cc' | 'ccOn' | 'editableFields' | 'approverRequired'
> & {
  assignees?: Assignee[]
  parallel?: ApprovalBranch[]
  join?: 'all' | 'any'
  cc?: Assignee[]
  ccOn?: CCOn
  editableFields?: string[]
  approverRequired?: string[]
}

export const ASSIGNEE_KINDS = [
  'user',
  'role',
  'managerOf',
  'departmentLeaderOf',
  'field',
  'expr',
  'managerChain',
  'leaderChain',
  'departmentLeader',
  'position',
  'roleInDepartment',
] as const
export type AssigneeKind = (typeof ASSIGNEE_KINDS)[number]

/** 值为对象（而非字符串）的审批人类型。 */
export const STRUCTURED_KINDS: readonly AssigneeKind[] = [
  'managerChain',
  'leaderChain',
  'departmentLeader',
  'position',
  'roleInDepartment',
]

/** 逐级展开为多个审批节点的类型。 */
export const CHAIN_KINDS: readonly AssigneeKind[] = ['managerChain', 'leaderChain']

export function assigneeKind(a: Assignee): AssigneeKind | undefined {
  return ASSIGNEE_KINDS.find((k) => a[k] !== undefined)
}

/** newAssignee 是切换审批人类型时的默认值。 */
export function newAssignee(kind: AssigneeKind): Assignee {
  switch (kind) {
    case 'managerChain':
      return { managerChain: { of: 'self.owner_id', maxLevels: 5 } }
    case 'leaderChain':
      return { leaderChain: {} }
    case 'departmentLeader':
      return { departmentLeader: {} }
    case 'position':
      return { position: { code: '' } }
    case 'roleInDepartment':
      return { roleInDepartment: { role: '' } }
    default:
      return { [kind]: '' }
  }
}

export interface BranchSummary {
  name: string
  label: string
  mode: ApprovalMode
  assignees: AssigneeKind[]
  conditional?: boolean
}

export interface StepSummary {
  mode: string
  assignees: AssigneeKind[]
  /** 审批人中有逐级展开的类型。 */
  chain?: boolean
  branches?: BranchSummary[]
  join?: 'all' | 'any'
  /** 抄送项数。 */
  cc?: number
  ccOn?: CCOn
  /** 审批人可填写的字段数。 */
  editableFields?: number
}

export interface ApprovalNode {
  id: string
  label: string
  type: 'start' | 'end' | 'step'
  index?: number
  conditional?: boolean
  summary?: StepSummary
}

const kindsOf = (as: readonly Assignee[] | undefined): AssigneeKind[] =>
  (as ?? []).flatMap((x) => assigneeKind(x) ?? [])

function summarize(s: ApprovalStep): StepSummary {
  const out: StepSummary = { mode: s.mode ?? 'single', assignees: kindsOf(s.assignees) }
  const all = [...(s.assignees ?? []), ...(s.parallel ?? []).flatMap((b) => b.assignees ?? [])]
  if (all.some((a) => CHAIN_KINDS.includes(assigneeKind(a) as AssigneeKind))) out.chain = true
  if (s.parallel?.length) {
    out.branches = s.parallel.map((b) => {
      const x: BranchSummary = {
        name: b.name,
        label: b.title ?? b.name,
        mode: b.mode ?? 'single',
        assignees: kindsOf(b.assignees),
      }
      if (b.when) x.conditional = true
      return x
    })
    out.join = s.join ?? 'all'
  }
  if (s.cc?.length) {
    out.cc = s.cc.length
    out.ccOn = s.ccOn ?? 'enter'
  }
  if (s.editableFields?.length) out.editableFields = s.editableFields.length
  return out
}

export function approvalGraph(a: ApprovalResource | undefined): {
  nodes: ApprovalNode[]
  edges: { id: string; source: string; target: string }[]
} {
  const steps = (a?.spec?.steps ?? []) as ApprovalStep[]
  const nodes: ApprovalNode[] = [{ id: '__start', label: '__start', type: 'start' }]
  steps.forEach((s, i) => {
    const n: ApprovalNode = { id: s.name, label: s.title ?? s.name, type: 'step', index: i, summary: summarize(s) }
    if (s.when) n.conditional = true
    nodes.push(n)
  })
  nodes.push({ id: '__end', label: '__end', type: 'end' })
  const edges = nodes.slice(1).map((n, i) => {
    const source = nodes[i]?.id ?? ''
    return { id: `${source}->${n.id}`, source, target: n.id }
  })
  return { nodes, edges }
}

const STEPS = ['spec', 'steps'] as const

function steps(doc: YamlDoc): ApprovalStep[] {
  return (getAt(doc, STEPS) as ApprovalStep[] | undefined) ?? []
}

/** addStep 在 after 之后插入新步骤（省略时追加），返回步骤名。 */
export function addStep(doc: YamlDoc, after?: string): string {
  const ss = steps(doc)
  const name = uniqueName(
    'step',
    ss.map((s) => s.name),
  )
  const at = after === undefined ? undefined : ss.findIndex((s) => s.name === after) + 1
  appendItem(doc, STEPS, { name, title: '审批', assignees: [{ role: '' }], mode: 'any' }, at)
  return name
}

export function updateStep(doc: YamlDoc, index: number, patch: Partial<ApprovalStep>): void {
  if (patch.name !== undefined) {
    if (checkName('resource', patch.name)) throw new Error(`步骤名 ${patch.name} 不符合 api_name 规则`)
    if (steps(doc).some((s, i) => i !== index && s.name === patch.name)) throw new Error(`步骤 ${patch.name} 已存在`)
  }
  for (const [k, v] of Object.entries(patch)) {
    const empty = v === undefined || v === '' || (Array.isArray(v) && v.length === 0)
    setAt(doc, [...STEPS, index, k], empty ? undefined : v)
  }
}

export function removeStep(doc: YamlDoc, index: number): void {
  if (steps(doc).length <= 1) throw new Error('审批至少需要一个步骤')
  removeItem(doc, STEPS, index)
}

export function moveStep(doc: YamlDoc, from: number, to: number): void {
  moveItem(doc, STEPS, from, to)
}

export function setApprovalProp(
  doc: YamlDoc,
  key: 'object' | 'onReject' | 'allowWithdraw' | 'timeout' | 'lockRecord' | 'dedupe' | 'selfApprove' | 'allowDelegate',
  value: unknown,
): void {
  setAt(doc, ['spec', key], value === '' ? undefined : value)
}

// ---------- 并行分支（ADR-073）：parallel 与 assignees 互斥 ----------

const stepPath = (i: number) => [...STEPS, i] as const

function stepAt(doc: YamlDoc, i: number): ApprovalStep | undefined {
  return getAt(doc, stepPath(i)) as ApprovalStep | undefined
}

/**
 * addBranch 给步骤追加并行分支。普通步骤第一次加分支时转为并行步骤：原审批人与方式移到第一个分支，
 * 再追加一个新分支（并行至少两个分支才有意义），join 默认 all。返回新分支名。
 */
export function addBranch(doc: YamlDoc, index: number): string {
  const s = stepAt(doc, index)
  if (!s) throw new Error('步骤不存在')
  const p = stepPath(index)
  const blank = (name: string, n: number): ApprovalBranch => ({
    name,
    title: `分支 ${n}`,
    assignees: [{ role: '' }],
    mode: 'any',
  })
  if (!s.parallel?.length) {
    const first: ApprovalBranch = {
      name: 'branch',
      title: '分支 1',
      assignees: s.assignees?.length ? s.assignees : [{ role: '' }],
      mode: s.mode ?? 'single',
    }
    const second = blank('branch_2', 2)
    setAt(doc, [...p, 'assignees'], undefined)
    setAt(doc, [...p, 'mode'], undefined)
    setAt(doc, [...p, 'join'], s.join ?? 'all')
    setAt(doc, [...p, 'parallel'], [first, second])
    return second.name
  }
  const name = uniqueName(
    'branch',
    s.parallel.map((b) => b.name),
  )
  appendItem(doc, [...p, 'parallel'], blank(name, s.parallel.length + 1))
  return name
}

export function updateBranch(doc: YamlDoc, index: number, branch: number, patch: Partial<ApprovalBranch>): void {
  const bs = stepAt(doc, index)?.parallel ?? []
  if (!bs[branch]) throw new Error('分支不存在')
  if (patch.name !== undefined) {
    if (checkName('resource', patch.name)) throw new Error(`分支名 ${patch.name} 不符合 api_name 规则`)
    if (bs.some((b, i) => i !== branch && b.name === patch.name)) throw new Error(`分支 ${patch.name} 已存在`)
  }
  for (const [k, v] of Object.entries(patch)) {
    const empty = v === undefined || v === '' || (Array.isArray(v) && v.length === 0)
    setAt(doc, [...stepPath(index), 'parallel', branch, k], empty ? undefined : v)
  }
}

/** removeBranch 删除分支；只剩一个分支时转回普通步骤（审批人与方式回到步骤上，删除 join）。 */
export function removeBranch(doc: YamlDoc, index: number, branch: number): void {
  const p = stepPath(index)
  removeItem(doc, [...p, 'parallel'], branch)
  const left = stepAt(doc, index)?.parallel ?? []
  if (left.length > 1) return
  const only = left[0]
  setAt(doc, [...p, 'parallel'], undefined)
  setAt(doc, [...p, 'join'], undefined)
  setAt(doc, [...p, 'assignees'], only?.assignees?.length ? only.assignees : [{ role: '' }])
  if (only?.mode) setAt(doc, [...p, 'mode'], only.mode)
}

export function setJoin(doc: YamlDoc, index: number, join: 'all' | 'any'): void {
  setAt(doc, [...stepPath(index), 'join'], join)
}

// ---------- 抄送与审批人填写字段（ADR-073） ----------

/** setCC 设置抄送；清空时一并删除 ccOn。 */
export function setCC(doc: YamlDoc, index: number, cc: Assignee[]): void {
  const p = stepPath(index)
  setAt(doc, [...p, 'cc'], cc.length ? cc : undefined)
  if (!cc.length) setAt(doc, [...p, 'ccOn'], undefined)
}

export function setCCOn(doc: YamlDoc, index: number, on: CCOn | undefined): void {
  setAt(doc, [...stepPath(index), 'ccOn'], on)
}

/** setEditableFields 设置审批人可填写的字段；不再可填的字段同步移出 approverRequired。 */
export function setEditableFields(doc: YamlDoc, index: number, fields: string[]): void {
  const p = stepPath(index)
  setAt(doc, [...p, 'editableFields'], fields.length ? fields : undefined)
  const req = (stepAt(doc, index)?.approverRequired ?? []).filter((f) => fields.includes(f))
  setAt(doc, [...p, 'approverRequired'], req.length ? req : undefined)
}

/** setApproverRequired 设置审批时必填的字段（只保留可填写字段中的项）。 */
export function setApproverRequired(doc: YamlDoc, index: number, fields: string[]): void {
  const editable = stepAt(doc, index)?.editableFields ?? []
  const req = fields.filter((f) => editable.includes(f))
  setAt(doc, [...stepPath(index), 'approverRequired'], req.length ? req : undefined)
}

// ---------- 拒绝后的去向（ADR-074） ----------

/** 拒绝后退回到：任一已完成步骤、上一步、发起人、终止，或指定步骤名。 */
export type RejectTo = 'any_previous' | 'previous' | 'initiator' | 'terminate' | (string & {})
export type Resubmit = 'from_start' | 'to_returner'
export interface OnReject {
  to: RejectTo
  resubmit?: Resubmit
}

const LEGACY: Record<string, RejectTo> = {
  back_to_initiator: 'initiator',
  back_to_previous: 'previous',
  terminate: 'terminate',
}

/** onRejectOf 把 onReject 的两种写法（旧字符串 / 对象）统一为对象；缺省为退回发起人。 */
export function onRejectOf(v: unknown): OnReject {
  if (typeof v === 'string') return { to: LEGACY[v] ?? v }
  if (v && typeof v === 'object' && typeof (v as OnReject).to === 'string') {
    const o = v as OnReject
    return o.resubmit ? { to: o.to, resubmit: o.resubmit } : { to: o.to }
  }
  return { to: 'initiator' }
}

/** setOnReject：能用旧写法表达的（不带 resubmit 的发起人 / 上一步 / 终止）写成字符串，其余写成对象。 */
export function setOnReject(doc: YamlDoc, v: OnReject | undefined): void {
  const legacy = v && Object.entries(LEGACY).find(([, to]) => to === v.to)?.[0]
  const value = !v
    ? undefined
    : legacy && !v.resubmit
      ? legacy
      : v.resubmit
        ? { to: v.to, resubmit: v.resubmit }
        : { to: v.to }
  setApprovalProp(doc, 'onReject', value)
}

export function newApproval(apiVersion: string, name: string, title: string, object: string): ApprovalResource {
  if (checkName('approval', name)) throw new Error(`审批名 ${name} 不可用（capability_ 前缀只用于能力审批）`)
  return {
    apiVersion: apiVersion as ApprovalResource['apiVersion'],
    kind: 'Approval',
    metadata: { name, title },
    spec: { object, steps: [{ name: 'step', title: '审批', assignees: [{ role: '' }], mode: 'any' }] },
  }
}
