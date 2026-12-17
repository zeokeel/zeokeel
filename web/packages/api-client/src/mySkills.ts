// 我的技能（第 21.3.9 节，ADR-335～338）：员工的个人技能、团队分发技能的本人开关、从对话生成草稿、管理员概况与提升。
// 步骤门控、输入输出契约、经验笔记与状态的思路参考 SOP.md（MIT），只借鉴思路。桌面与手机端共用。
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>
type MutOpts = { idempotencyKey?: string; signal?: AbortSignal }
type ReadOpts = { signal?: AbortSignal }
const ro = (o: ReadOpts) => (o.signal ? { signal: o.signal } : {})

export type SkillStatus = 'enabled' | 'trial' | 'disabled'
export type SkillGate = 'auto' | 'checkpoint' | 'confirm'
export type SkillOutputKind = 'file' | 'record' | 'message'
export type SkillSource = 'mine' | 'team'

export interface SkillStep {
  title: string
  detail?: string
  gate: SkillGate
}
export interface SkillInput {
  name: string
  description?: string
  required?: boolean
}
export interface SkillOutput {
  kind: SkillOutputKind
  description: string
}
export interface SkillFile {
  name: string
  content: string
}
export interface SkillNote {
  text: string
  verified?: string
}

export interface MySkillItem {
  id: string
  /** 技能标识（输入框 / 引用技能用；界面不显示）。 */
  name: string
  title: string
  description?: string
  when: string
  source: SkillSource
  scopeLevel: string
  ownerDeptId: string | null
  status: SkillStatus
  shareRequested: boolean
  fileCount: number
  noteCount: number
  stepCount: number
  lastSuccessAt: string | null
  /** 超过 90 天没有成功使用。 */
  stale: boolean
  createdAt: string
  updatedAt: string
}

export interface MySkillDetail extends MySkillItem {
  instructions: string
  steps: SkillStep[]
  inputs: SkillInput[]
  outputs: SkillOutput[]
  files: SkillFile[]
  notes: SkillNote[]
  /** 团队技能会用到的能力（界面映射为应用名，不显示 ID）。 */
  capabilities?: string[]
  sourceConversationIds?: string[]
  sourceTaskIds?: string[]
}

export interface MySkillList {
  items: MySkillItem[]
  mineCount: number
  mineLimit: number
}

export interface SkillDraft {
  title: string
  description?: string
  when: string
  instructions?: string
  steps: SkillStep[]
  inputs?: SkillInput[]
  outputs?: SkillOutput[]
  files?: SkillFile[]
  generated: 'model' | 'basic'
  sourceConversationIds?: string[]
  sourceTaskIds?: string[]
}

export interface SkillSaveInput {
  id?: string
  title: string
  description?: string
  when: string
  instructions?: string
  status?: SkillStatus
  steps?: SkillStep[]
  inputs?: SkillInput[]
  outputs?: SkillOutput[]
  files?: SkillFile[]
  notes?: SkillNote[]
  sourceConversationIds?: string[]
  sourceTaskIds?: string[]
}

export interface SkillShareRequest {
  id: string
  title: string
  when: string
  ownerId: string
  ownerName: string
  requestedAt: string
}

export interface SkillOverview {
  total: number
  owners: number
  shareRequests: SkillShareRequest[]
}

export const MY_SKILLS_KEY = ['platform.skill.mine.list'] as const
export const mySkillKey = (id: string) => ['platform.skill.mine.get', id] as const
export const SKILL_OVERVIEW_KEY = ['platform.skill.personal.overview'] as const
/** 个人偏好：完成多步任务后是否提示 "存为技能"（false = 不再提示）。 */
export const SKILL_SUGGEST_PREF = 'assistant.skillSuggest'

export async function listMySkills(client: Caller, opts: ReadOpts = {}): Promise<MySkillList> {
  return client.call<MySkillList>('platform.skill.mine.list', {}, ro(opts))
}

export async function getMySkill(client: Caller, id: string, opts: ReadOpts = {}): Promise<MySkillDetail> {
  return client.call<MySkillDetail>('platform.skill.mine.get', { id }, ro(opts))
}

export async function saveMySkill(client: Caller, input: SkillSaveInput, opts: MutOpts = {}): Promise<MySkillDetail> {
  return client.call<MySkillDetail>('platform.skill.mine.save', { ...input }, opts)
}

export async function setMySkillStatus(
  client: Caller,
  id: string,
  status: SkillStatus,
  opts: MutOpts = {},
): Promise<MySkillDetail> {
  return client.call<MySkillDetail>('platform.skill.mine.set_status', { id, status }, opts)
}

export async function deleteMySkill(
  client: Caller,
  id: string,
  opts: MutOpts = {},
): Promise<{ id: string; deleted: boolean }> {
  return client.call<{ id: string; deleted: boolean }>('platform.skill.mine.delete', { id }, opts)
}

export async function shareMySkill(
  client: Caller,
  id: string,
  cancel = false,
  opts: MutOpts = {},
): Promise<MySkillDetail> {
  return client.call<MySkillDetail>('platform.skill.mine.share', cancel ? { id, cancel: true } : { id }, opts)
}

export async function draftSkill(
  client: Caller,
  input: { conversationIds?: string[]; taskIds?: string[] },
  opts: ReadOpts = {},
): Promise<SkillDraft> {
  return client.call<SkillDraft>('platform.skill.mine.draft', { ...input }, ro(opts))
}

export async function skillOverview(client: Caller, opts: ReadOpts = {}): Promise<SkillOverview> {
  return client.call<SkillOverview>('platform.skill.personal.overview', {}, ro(opts))
}

export async function promoteSkill(
  client: Caller,
  id: string,
  name: string,
  opts: MutOpts = {},
): Promise<{ id: string; name?: string }> {
  return client.call<{ id: string; name?: string }>('platform.skill.promote', { id, name }, opts)
}

// ---- 纯逻辑 ----

export type MySkillFilter = 'all' | 'mine' | 'team'

export function filterMySkills(items: readonly MySkillItem[], f: MySkillFilter): MySkillItem[] {
  return f === 'all' ? [...items] : items.filter((i) => i.source === f)
}

/** 编辑器表单（各字段都是确定值，便于受控组件）。 */
export interface SkillForm {
  title: string
  description: string
  when: string
  instructions: string
  status: SkillStatus
  steps: { title: string; detail: string; gate: SkillGate }[]
  inputs: { name: string; description: string; required: boolean }[]
  outputs: SkillOutput[]
  files: SkillFile[]
  notes: SkillNote[]
}

export function emptySkillForm(): SkillForm {
  return {
    title: '',
    description: '',
    when: '',
    instructions: '',
    status: 'enabled',
    steps: [],
    inputs: [],
    outputs: [],
    files: [],
    notes: [],
  }
}

function normSteps(steps: readonly SkillStep[] | undefined): SkillForm['steps'] {
  return (steps ?? []).map((s) => ({ title: s.title, detail: s.detail ?? '', gate: s.gate ?? 'auto' }))
}
function normInputs(inputs: readonly SkillInput[] | undefined): SkillForm['inputs'] {
  return (inputs ?? []).map((i) => ({ name: i.name, description: i.description ?? '', required: i.required ?? false }))
}

export function formFromDetail(d: MySkillDetail): SkillForm {
  return {
    title: d.title,
    description: d.description ?? '',
    when: d.when,
    instructions: d.instructions ?? '',
    status: d.status,
    steps: normSteps(d.steps),
    inputs: normInputs(d.inputs),
    outputs: [...(d.outputs ?? [])],
    files: [...(d.files ?? [])],
    notes: [...(d.notes ?? [])],
  }
}

export function formFromDraft(d: SkillDraft): SkillForm {
  return {
    title: d.title,
    description: d.description ?? '',
    when: d.when,
    instructions: d.instructions ?? '',
    status: 'enabled',
    steps: normSteps(d.steps),
    inputs: normInputs(d.inputs),
    outputs: [...(d.outputs ?? [])],
    files: [...(d.files ?? [])],
    notes: [],
  }
}

export type SkillFormProblems = Partial<
  Record<'title' | 'when' | 'instructions' | 'files', 'required' | 'tooLong' | 'invalid'>
>

/** 前端校验（与后端一致的主要规则）；没有问题时返回空对象。 */
export function skillFormProblems(f: SkillForm): SkillFormProblems {
  const out: SkillFormProblems = {}
  const title = f.title.trim()
  if (!title) out.title = 'required'
  else if ([...title].length > 60) out.title = 'tooLong'
  const when = f.when.trim()
  if (!when) out.when = 'required'
  else if ([...when].length > 300) out.when = 'tooLong'
  if (!f.instructions.trim() && !f.steps.some((s) => s.title.trim())) out.instructions = 'required'
  const names = new Set<string>()
  for (const file of f.files) {
    const n = file.name.trim()
    if (!n || /[/\\]/.test(n) || n === '.' || n === '..' || names.has(n) || file.content.length > 64 * 1024) {
      out.files = 'invalid'
      break
    }
    names.add(n)
  }
  return out
}

/** 表单 → mine.save 输入：去首尾空白、丢弃空步骤 / 空输入 / 空产出，带上 id 与来源。 */
export function skillFormToInput(
  f: SkillForm,
  extra: { id?: string; sourceConversationIds?: string[]; sourceTaskIds?: string[] } = {},
): SkillSaveInput {
  const steps = f.steps
    .filter((s) => s.title.trim())
    .map((s) => ({ title: s.title.trim(), ...(s.detail.trim() ? { detail: s.detail.trim() } : {}), gate: s.gate }))
  const inputs = f.inputs
    .filter((i) => i.name.trim())
    .map((i) => ({
      name: i.name.trim(),
      ...(i.description.trim() ? { description: i.description.trim() } : {}),
      required: i.required,
    }))
  const outputs = f.outputs
    .filter((o) => o.description.trim())
    .map((o) => ({ kind: o.kind, description: o.description.trim() }))
  return {
    ...(extra.id ? { id: extra.id } : {}),
    title: f.title.trim(),
    description: f.description.trim(),
    when: f.when.trim(),
    instructions: f.instructions.trim(),
    status: f.status,
    steps,
    inputs,
    outputs,
    files: f.files.map((x) => ({ name: x.name.trim(), content: x.content })),
    notes: f.notes.filter((n) => n.text.trim()).map((n) => ({ ...n, text: n.text.trim() })),
    ...(extra.sourceConversationIds?.length ? { sourceConversationIds: extra.sourceConversationIds } : {}),
    ...(extra.sourceTaskIds?.length ? { sourceTaskIds: extra.sourceTaskIds } : {}),
  }
}

/**
 * 完成多步任务后是否轻提示 "要把这次做法存为技能吗？"：≥3 步、有写操作（改了数据、跑了命令或写了文件）、任务已完成、
 * 员工没关闭提示、本次没有用技能。只查资料的简单问答不提示（U9，ADR-365）。
 */
export function shouldSuggestSkill(i: {
  steps: number
  done: boolean
  dismissed: boolean
  usedSkill: boolean
  hadWrite: boolean
}): boolean {
  return i.done && !i.dismissed && !i.usedSkill && i.hadWrite && i.steps >= 3
}
