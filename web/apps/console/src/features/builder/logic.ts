// 新建向导与构建工作室的纯逻辑（第 14.6、14.7、12.11.3 节）。

import { appKeyProblem } from '@zeokeel/api-client'

/** AI 创建时自动生成应用名称（ADR-555）：模板标题优先，否则取需求描述的第一个短句，最长 24 字。 */
export function autoAppName(description: string, templateTitle?: string, fallback = '未命名应用'): string {
  const tpl = templateTitle?.trim()
  if (tpl) return tpl.slice(0, 64)
  const first = (description ?? '')
    .split(/[\r\n，。；;,.!?！？]/)
    .map((s) => s.trim())
    .find(Boolean)
  const name = (first ?? '').replace(/\s+/g, ' ').trim().slice(0, 24).trim()
  return name || fallback
}

/** AI 创建时自动生成应用标识（ADR-555）：模板名优先；不可用或已被占用时回退到 app + 5 位随机字符。 */
export function autoAppKey(
  template: string | undefined,
  taken: ReadonlySet<string> = new Set(),
  random: () => number = Math.random,
): string {
  if (template) {
    const fromTemplate = template
      .toLowerCase()
      .replace(/[^a-z0-9]/g, '')
      .slice(0, 24)
    if (!appKeyProblem(fromTemplate) && !taken.has(fromTemplate)) return fromTemplate
  }
  for (let i = 0; i < 32; i++) {
    const key =
      'app' +
      Math.floor(random() * 36 ** 5)
        .toString(36)
        .padStart(5, '0')
    if (!appKeyProblem(key) && !taken.has(key)) return key
  }
  return 'app' + Date.now().toString(36).slice(-5)
}

/** 向导步骤（0 起）：① 描述 / 选模板 ② AI 生成或分步构建 ③ 预览 ④ 测试版试用 ⑤ 发布。 */
export type WizardStepIndex = 0 | 1 | 2 | 3 | 4

export interface WizardState {
  app?: { launchedAt?: string | null }
  draft?: { exists: boolean; valid: boolean }
  testenv?: { status: string; inSync: boolean }
  /** 个人偏好 wizard.<key>.step（用户手动停在的步骤）。 */
  remembered?: number
}

/**
 * 由 app / draft / testenv 状态推导向导当前步骤（第 14.6 节，不另存）：
 * 应用未创建 → ①；未发布且无草稿或草稿有错误 → ②；草稿有效 → ③（记住的 ④⑤ 优先，⑤ 要求测试版 ready 且已同步）；
 * launchedAt 非空 → 向导已完成。
 */
export function wizardStep(s: WizardState): WizardStepIndex | 'done' {
  if (!s.app) return 0
  if (s.app.launchedAt) return 'done'
  if (!s.draft?.exists || !s.draft.valid) return 1
  const synced = s.testenv?.status === 'ready' && s.testenv.inSync
  const max = synced ? 4 : 3
  const r = s.remembered ?? 2
  return Math.min(Math.max(r, 2), max) as WizardStepIndex
}

/** 分步构建的子步骤（第 14.7 节）。 */
export type StepsSubstep = 'objects' | 'fields' | 'roles' | 'flows' | 'pages'

export const STEPS_SUBSTEPS: readonly StepsSubstep[] = ['objects', 'fields', 'roles', 'flows', 'pages']

interface Res {
  kind: string
  name: string
  value: unknown
}

const isRecord = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === 'object' && !Array.isArray(v)

function fieldNames(r: Res): string[] {
  const spec = isRecord(r.value) && isRecord(r.value.spec) ? r.value.spec : {}
  const schema = isRecord(spec.schema) ? spec.schema : {}
  return Object.keys(isRecord(schema.properties) ? schema.properties : {})
}

/** 子步骤的最少要求是否满足（"下一步" 可用的条件）。 */
export function stepsSubstepDone(step: StepsSubstep, resources: readonly Res[]): boolean {
  const objects = resources.filter((r) => r.kind === 'Object')
  switch (step) {
    case 'objects':
      return objects.length > 0
    case 'fields':
      return objects.length > 0 && objects.every((o) => fieldNames(o).some((f) => !f.startsWith('_')))
    case 'roles':
      return resources.some((r) => r.kind === 'Role' && r.name !== 'admin')
    default:
      return true
  }
}

export interface SuggestionInput {
  draftErrors: number
  launched: boolean
  /** 草稿相对正式版有变更。 */
  hasChanges?: boolean
  testenv?: { status: string; inSync: boolean; records: Record<string, number>; usage: { mutations7d: number } }
  /** 正式版成员数（含应用管理员）。 */
  prodMembers?: number
}

export type Suggestion =
  | { key: 'fix'; count: number }
  | { key: 'seed' }
  | { key: 'publish' }
  | { key: 'invite' }
  | { key: 'build' }

/**
 * 概览页 "下一步建议"（第 12.11.3 节）：草稿有错误 → 修复 N 个问题；测试版无数据 → 生成示例数据；
 * 测试版已试用且有变更 → 发布到正式版；已上线无成员 → 邀请使用者；构建中且没有任何变更 → 去构建。
 */
export function nextSuggestions(s: SuggestionInput): Suggestion[] {
  if (s.draftErrors > 0) return [{ key: 'fix', count: s.draftErrors }]
  const out: Suggestion[] = []
  const te = s.testenv
  if (te && te.status !== 'none') {
    const rows = Object.values(te.records).reduce((a, b) => a + b, 0)
    if (rows === 0) return [{ key: 'seed' }]
    if (s.hasChanges && (te.usage.mutations7d > 0 || rows > 0)) out.push({ key: 'publish' })
  } else if (s.hasChanges) {
    out.push({ key: 'publish' })
  }
  if (!s.launched && !s.hasChanges && out.length === 0 && !te) out.push({ key: 'build' })
  if (s.launched && (s.prodMembers ?? 0) <= 1) out.push({ key: 'invite' })
  return out
}

interface VersionLike {
  content?: { resources: unknown[] } | undefined
  sources?: Record<string, string> | undefined
}

export interface DraftChangeItem {
  id: string
  kind: string
  name: string
  title?: string
  change: 'added' | 'modified' | 'removed'
  before?: string
  after?: string
}

function titles(v: VersionLike | null | undefined): Map<string, string> {
  const m = new Map<string, string>()
  for (const r of v?.content?.resources ?? []) {
    if (
      isRecord(r) &&
      isRecord(r.metadata) &&
      typeof r.metadata.id === 'string' &&
      typeof r.metadata.title === 'string'
    ) {
      m.set(r.metadata.id, r.metadata.title)
    }
  }
  return m
}

/** 草稿相对正式版的变更清单（第 12.11.3 节概览，逐项 "撤销"）：draft.plan 的资源级差异 + 两个版本中的资源文本。 */
export function draftChangeItems(
  changes: ReadonlyArray<{ change: string; kind: string; name: string; id: string }>,
  draft: VersionLike | null | undefined,
  published: VersionLike | null | undefined,
): DraftChangeItem[] {
  const dt = titles(draft)
  const pt = titles(published)
  return changes.map((c) => {
    const change = c.change as DraftChangeItem['change']
    const title = dt.get(c.id) ?? pt.get(c.id)
    const out: DraftChangeItem = { id: c.id, kind: c.kind, name: c.name, ...(title ? { title } : {}), change }
    const before = published?.sources?.[c.id]
    const after = draft?.sources?.[c.id]
    if (change !== 'added' && before !== undefined) out.before = before
    if (change !== 'removed' && after !== undefined) out.after = after
    return out
  })
}

/** 构建工作室的设计器入口（第 12.2 节）：数据模型、流程与审批、页面与导航。 */
export type StudioFocus = 'model' | 'flows' | 'pages'

/** 各入口列出的资源 kind（其余 kind 在 "高级 · DSL 源码" 中编辑；角色在 "角色与权限" 页）。 */
export const FOCUS_KINDS: Record<StudioFocus, readonly string[]> = {
  model: ['Object'],
  flows: ['Workflow', 'Approval'],
  pages: ['View', 'Form', 'Navigation'],
}

/**
 * 打开设计器时选中的资源（"<kind>/<name>" 或 relations）：地址中给出的名称优先（/model/:object、/flows/:name），
 * 否则数据模型选第一个对象、流程选第一个审批或自动化、页面选第一个视图 / 表单 / 导航；都没有时数据模型打开关系图，其余不选中。
 */
export function focusSelection(resources: readonly Res[], focus: StudioFocus, name?: string): string | undefined {
  const kinds = focus === 'flows' ? ['Approval', 'Workflow'] : FOCUS_KINDS[focus]
  const ref = (r: Res | undefined) => (r ? `${r.kind}/${r.name}` : undefined)
  const named = name ? resources.find((r) => kinds.includes(r.kind) && r.name === name) : undefined
  const first = kinds.map((k) => resources.find((r) => r.kind === k)).find((r) => r !== undefined)
  return ref(named ?? first) ?? (focus === 'model' ? 'relations' : undefined)
}

/** 设计器中选中项对应的深链接地址（数据模型 /model/:object、流程与审批 /flows/:name）；没有深链接时为 undefined。 */
export function focusPath(app: string, focus: StudioFocus, selection: string): string | undefined {
  const base = `/studio/${encodeURIComponent(app)}/${focus}`
  if (focus === 'pages') return undefined
  if (selection === 'relations') return focus === 'model' ? base : undefined
  const [kind = '', name = ''] = selection.split('/')
  if (!FOCUS_KINDS[focus].includes(kind) || !name) return undefined
  return `${base}/${encodeURIComponent(name)}`
}

interface RoleMembers {
  role: { name: string; title: string }
  members: ReadonlyArray<{
    subjectType: 'user' | 'group' | 'department'
    subjectId: string
    displayName: string
    includeSubDepartments: boolean
    scopeDepartmentId?: string | null
    scopeIncludeChildren?: boolean
  }>
}

export interface CopyRow {
  key: string
  role: string
  roleTitle: string
  subjectType: 'user' | 'group' | 'department'
  subjectId: string
  displayName: string
  includeSubDepartments: boolean
  /** 按部门授予的绑定负责的部门（ADR-071）。 */
  scopeDepartmentId?: string
  scopeIncludeChildren?: boolean
}

/** 成员绑定的键：类型 / ID / 负责部门（同一人可在不同部门各有一条）。 */
const memberKey = (x: { subjectType: string; subjectId: string; scopeDepartmentId?: string | null }) =>
  x.scopeDepartmentId ? `${x.subjectType}/${x.subjectId}/${x.scopeDepartmentId}` : `${x.subjectType}/${x.subjectId}`

/** "从测试版复制成员"（第 6.20.7 节）：测试版绑定中、正式版同名角色下还没有的行；正式版没有的角色跳过。 */
export function copyCandidates(test: readonly RoleMembers[], prod: readonly RoleMembers[]): CopyRow[] {
  const prodRoles = new Map(prod.map((r) => [r.role.name, new Set(r.members.map((x) => memberKey(x)))]))
  const out: CopyRow[] = []
  for (const r of test) {
    const have = prodRoles.get(r.role.name)
    if (!have) continue
    for (const x of r.members) {
      const k = memberKey(x)
      if (have.has(k)) continue
      const row: CopyRow = {
        key: `${r.role.name}/${k}`,
        role: r.role.name,
        roleTitle: r.role.title,
        subjectType: x.subjectType,
        subjectId: x.subjectId,
        displayName: x.displayName,
        includeSubDepartments: x.includeSubDepartments,
      }
      if (x.scopeDepartmentId) {
        row.scopeDepartmentId = x.scopeDepartmentId
        row.scopeIncludeChildren = x.scopeIncludeChildren ?? false
      }
      out.push(row)
    }
  }
  return out
}

interface TemplateLike {
  name: string
  title: string
  summary: string
  category: string
  industries?: string[]
  tags?: string[]
}

/** 模板库筛选（第 12.11.4 节）：分类、关键字（名称 / 标题 / 摘要 / 标签）、行业。 */
export function filterTemplates<T extends TemplateLike>(
  items: readonly T[],
  f: { category?: string | undefined; q?: string | undefined; industry?: string | undefined },
): T[] {
  const q = f.q?.trim().toLowerCase()
  return items.filter(
    (x) =>
      (!f.category || x.category === f.category) &&
      (!f.industry || (x.industries ?? []).includes(f.industry)) &&
      (!q || [x.name, x.title, x.summary, ...(x.tags ?? [])].some((s) => s.toLowerCase().includes(q))),
  )
}

export function templateIndustries(items: readonly TemplateLike[]): string[] {
  return [...new Set(items.flatMap((x) => x.industries ?? []))].sort()
}

export interface VersionChange {
  change: 'added' | 'modified' | 'removed'
  kind: string
  name: string
  id: string
}

function resourceIndex(v: VersionLike | null | undefined): Map<string, { kind: string; name: string }> {
  const m = new Map<string, { kind: string; name: string }>()
  for (const r of v?.content?.resources ?? []) {
    if (isRecord(r) && isRecord(r.metadata) && typeof r.metadata.id === 'string' && typeof r.kind === 'string') {
      m.set(r.metadata.id, { kind: r.kind, name: String(r.metadata.name ?? '') })
    }
  }
  return m
}

/**
 * 草稿相对正式版的资源级差异：按资源稳定 ID 比较两个版本的资源文本（与后端 schema.ResourceChange 相同的形状）。
 * 草稿有错误时 draft.plan 不可用，变更清单仍要显示（第 12.11.3 节）。
 */
export function versionChanges(
  draft: VersionLike | null | undefined,
  published: VersionLike | null | undefined,
): VersionChange[] {
  const d = resourceIndex(draft)
  const p = resourceIndex(published)
  const out: VersionChange[] = []
  for (const [id, r] of d) {
    if (!p.has(id)) out.push({ change: 'added', ...r, id })
    else if (draft?.sources?.[id] !== published?.sources?.[id]) out.push({ change: 'modified', ...r, id })
  }
  for (const [id, r] of p) if (!d.has(id)) out.push({ change: 'removed', ...r, id })
  return out.sort((a, b) => a.kind.localeCompare(b.kind) || a.name.localeCompare(b.name))
}

/** 草稿中对象名 → 显示名（测试版记录数等处显示业务名称而不是 api_name）。 */
export function objectTitles(content: { resources: unknown[] } | undefined): Map<string, string> {
  const m = new Map<string, string>()
  for (const r of content?.resources ?? []) {
    if (isRecord(r) && r.kind === 'Object' && isRecord(r.metadata) && typeof r.metadata.name === 'string') {
      m.set(r.metadata.name, typeof r.metadata.title === 'string' ? r.metadata.title : r.metadata.name)
    }
  }
  return m
}

export interface AskTarget {
  kind: string
  name: string
  title?: string
}

function targetOf(r: Res | undefined, kind: string, name: string): AskTarget {
  const md = r && isRecord(r.value) && isRecord(r.value.metadata) ? r.value.metadata : {}
  return { kind: r?.kind ?? kind, name: r?.name ?? name, ...(typeof md.title === 'string' ? { title: md.title } : {}) }
}

const specOf = (r: Res) => (isRecord(r.value) && isRecord(r.value.spec) ? r.value.spec : {})

/**
 * 预览中 "让 AI 修改这里" 指向的资源（随输入上下文传给助手）：表单 → 对象的 Form（无则对象），
 * 列表 → 对象的表格视图（无则对象），流程 → 状态机所在对象或审批 / 自动化本身。
 */
export function askTarget(
  resources: readonly Res[],
  what: 'form' | 'list' | 'flow',
  name: string,
  flowKind?: 'state' | 'Approval' | 'Workflow',
): AskTarget {
  const object = resources.find((r) => r.kind === 'Object' && r.name === name)
  if (what === 'form') {
    const f = resources.find((r) => r.kind === 'Form' && specOf(r).object === name)
    return targetOf(f ?? object, 'Object', name)
  }
  if (what === 'list') {
    const v = resources.find(
      (r) => r.kind === 'View' && specOf(r).object === name && (specOf(r).type ?? 'table') === 'table',
    )
    return targetOf(v ?? object, 'Object', name)
  }
  if (!flowKind || flowKind === 'state') return targetOf(object, 'Object', name)
  return targetOf(
    resources.find((r) => r.kind === flowKind && r.name === name),
    flowKind,
    name,
  )
}

/** shownShots：模板详情截图轮播中显示的截图（去掉加载失败的；第 14.8.1 节：截图缺失时不报错）。 */
export function shownShots<T extends { file: string }>(
  shots: readonly T[] | undefined,
  failed: ReadonlySet<string>,
): T[] {
  return (shots ?? []).filter((s) => !failed.has(s.file))
}

/**
 * 选 / 换 / 取消模板时需求描述框的新值（第 14.6 节第 ① 步）：描述为空或仍是上一个模板的自动文本时，
 * 换成新模板的自动文本（取消选择时清空）；用户自己写的描述不动，返回 undefined。
 */
export function templateDescription(current: string, prevAuto: string | undefined, nextAuto: string | undefined) {
  const cur = current.trim()
  const untouched = cur === '' || (prevAuto !== undefined && cur === prevAuto.trim())
  if (!untouched) return undefined
  const next = nextAuto ?? ''
  return next === current ? undefined : next
}

/**
 * 首轮消息（第 14.6 节第 ② 步）：选了模板时为 "基于模板 <名> 调整：<描述>"。
 * 描述以该模板的自动文本（"基于<模板>：<对象>…"）开头时不再重复模板前缀：只有自动文本时原样发送，
 * 其后另有用户文字时只把用户文字作为调整内容。
 */
export function firstMessage(description: string, templateTitle?: string, autoText?: string): string {
  if (!templateTitle) return description
  if (autoText && description.startsWith(autoText)) {
    const rest = description.slice(autoText.length).trim()
    if (!rest) return description
    description = rest
  }
  return `基于模板 ${templateTitle} 调整：${description}`
}

/**
 * 测试版的能力分区是否已加载（第 6.20.3 节）：ready / syncing / blocked 时注册表有 "<key>@test" 分区
 * （与 cmd/zeokeel 的 testEnvApps 一致）。未加载时以测试版调用应用能力（如 role.list）只会得到 "能力不存在"。
 */
export function testEnvLoaded(status: string | undefined): boolean {
  return status === 'ready' || status === 'syncing' || status === 'blocked'
}

/** 向导 ② 进入时的动作（第 14.6 节）：等会话历史加载完，有会话就打开最近的一个，否则发出首轮消息（每个标签页一次）。 */
export type GenerateStart = { kind: 'wait' } | { kind: 'open'; id: string } | { kind: 'send' } | { kind: 'none' }

export function generateStart(s: {
  status: string
  /** 对话区为空（没有消息、没有当前会话）。 */
  empty: boolean
  historyLoaded: boolean
  /** 会话历史（按更新时间降序）。 */
  conversations: readonly { id: string }[]
  description: string
  /** 本标签页已经发过首轮消息（sessionStorage）。 */
  sent: boolean
}): GenerateStart {
  if (!s.empty) return { kind: 'none' }
  if (s.status !== 'ready' || !s.historyLoaded) return { kind: 'wait' }
  const latest = s.conversations[0]
  // 关闭页面、换标签页或重新登录后回到向导：首轮消息早已发出，打开最近的会话（含提议），不重复发送需求
  if (latest) return { kind: 'open', id: latest.id }
  if (!s.description || s.sent) return { kind: 'none' }
  return { kind: 'send' }
}
