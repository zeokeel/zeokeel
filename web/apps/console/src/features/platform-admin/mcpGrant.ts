// MCP 按人授权（platform.mcp.grant.*，第 20.4.1、20.6.7 节）：/admin/mcp 的纯逻辑与调用参数。
// 主路径是「选主体 → 选目标 → 选模板」，tool_filter 放在高级里；生效权限预览把三层最严与命中的授权来源讲清楚。
import type {
  ApiClient,
  AppItem,
  FederationListOutput,
  FederationServer,
  McpAccess,
  McpStage,
} from '@zeokeel/api-client'
import type { StatusTone } from '@zeokeel/ui'

export type ApiCaller = Pick<ApiClient, 'call'>

// ---------- 能力输入 / 输出的本地类型（后端 internal/platform/mcp_grant*.go；第 10.13 节） ----------

export type GrantSubjectType = 'user' | 'group' | 'department'

export interface GrantToolFilter {
  /** 缺省 / null 表示不限；[] 表示白名单为空（全部不允许）。 */
  allow?: string[] | null
  deny?: string[] | null
}

/** platform.mcp.grant.list / set / delete 的项。 */
export interface McpGrantItem {
  id: string
  subjectType: GrantSubjectType | (string & {})
  subjectId: string
  subjectName: string
  includeSubDepartments: boolean
  /** 应用 key、ext:<外部服务前缀>，或 null 表示全部应用。 */
  app: string | null
  maxStage: McpStage | (string & {})
  toolFilter: GrantToolFilter | null
  createdBy: string
  createdAt: string
}

export interface McpGrantListOutput {
  items: McpGrantItem[]
}

/** platform.mcp.grant.set 的输入。 */
export interface GrantSetInput {
  subjectType: GrantSubjectType
  subjectId: string
  /** 省略表示全部应用；不再自动覆盖之后新建的应用（第 20.4.1 节）。 */
  app?: string
  maxStage: McpStage
  includeSubDepartments?: boolean
  toolFilter?: { allow?: string[]; deny?: string[] }
}

/** platform.mcp.grant.effective 的输入与输出。 */
export interface McpGrantEffectiveInput {
  userId: string
  /** 应用 key 或 ext:<外部服务前缀>。 */
  app: string
  clientId?: string
}

export interface McpGrantEffectiveOutput {
  userId: string
  target: string
  /** 应用目标恒有值（未加载 / 未配置时按运行时默认 readonly）；外部服务目标为 null。旧后端可能给 null。 */
  appStage: McpStage | null
  /** 平台应用状态（active / disabled / provisioning / …）；外部服务目标为 null。 */
  appStatus?: string | null
  /** 给出 clientId 且为应用目标时有值；否则为 null。 */
  clientStage: McpStage | null
  /** 是否计入客户端策略（未给 clientId 或外部服务目标为 false；结果仅为上限）。 */
  clientPolicyApplied?: boolean
  grantStage: McpStage
  effectiveStage: McpStage
  /** null 表示不限；[] 表示全部不允许。 */
  allow: string[] | null
  deny: string[]
  /** 分级管理员不可见、但仍参与生效值合并的匹配授权数（只计数，不展示明细）。 */
  hiddenMatches?: number
  /** 调用者可见的命中授权来源（说明「为什么」）。 */
  matches: McpGrantItem[]
}

/** MCP 访问限制的管理范围（platform.me.permissions.mcpAccess，ADR-232、233）：all 全部；ext 只管外部服务。 */
export type McpRole = 'all' | 'ext'

/** 权限集的 mcpAccess → 页面范围；未加载或 none 时按受限范围处理（路由守卫已拦住没有 admin.mcp 的人）。 */
export function mcpRole(access: McpAccess | undefined): McpRole {
  return access === 'all' ? 'all' : 'ext'
}

// ---------- 模板 ↔ maxStage ----------

/** 授权模板：给管理员看的业务选项，映射到后端的 maxStage（off / readonly / write_confirm / write）。 */
export type GrantTemplate = 'readonly' | 'confirm' | 'write' | 'forbid'

/** 页面展示顺序：只读 → 写需确认 → 可写入 → 禁止（与 20.6.7 一致）。 */
export const GRANT_TEMPLATES: readonly GrantTemplate[] = ['readonly', 'confirm', 'write', 'forbid']

const TEMPLATE_STAGE: Readonly<Record<GrantTemplate, McpStage>> = {
  readonly: 'readonly',
  confirm: 'write_confirm',
  write: 'write',
  forbid: 'off',
}

const STAGE_TEMPLATE: Readonly<Record<string, GrantTemplate>> = {
  off: 'forbid',
  readonly: 'readonly',
  write_confirm: 'confirm',
  write: 'write',
}

export function templateStage(template: GrantTemplate | string | null | undefined): McpStage | undefined {
  return template && template in TEMPLATE_STAGE ? TEMPLATE_STAGE[template as GrantTemplate] : undefined
}

/** 授权（grant）的 maxStage → 编辑表单的模板；未知阶段按最安全的「禁止」处理，不静默放宽。 */
export function stageTemplate(stage: string | null | undefined): GrantTemplate {
  return (stage && STAGE_TEMPLATE[stage]) || 'forbid'
}

const STAGE_TONE: Readonly<Record<string, StatusTone>> = {
  off: 'error',
  readonly: 'processing',
  write_confirm: 'warning',
  write: 'success',
}

/** 阶段的业务语义色调：禁止→失败色、只读→一般标记、写需确认→警告、可写入→成功。 */
export function stageTone(stage: string): StatusTone {
  return STAGE_TONE[stage] ?? 'neutral'
}

// ---------- 目标（全部应用 / 应用 key / ext:<前缀>） ----------

/** 表单里表示「全部应用」的哨兵值（不会与合法应用 key 冲突）。 */
export const ALL_TARGET = '*'
/** 表单里表示「手填外部服务前缀」的哨兵值。 */
export const MANUAL_TARGET = '__manual_ext__'
export const EXT_TARGET_PREFIX = 'ext:'
export const APP_KEY_RE = /^[a-z][a-z0-9]{1,23}$/
export const EXT_PREFIX_RE = /^[a-z][a-z0-9]{1,15}$/
export const TOOL_NAME_RE = /^[A-Za-z0-9_.-]+$/

export function isExtTarget(app: string | null | undefined): app is string {
  return typeof app === 'string' && app.startsWith(EXT_TARGET_PREFIX)
}

export function extPrefixOf(app: string | null | undefined): string | undefined {
  return isExtTarget(app) ? app.slice(EXT_TARGET_PREFIX.length) : undefined
}

/** 从已加载的授权里推出涉及到的外部服务前缀（分级管理员拿不到外部服务清单时的降级来源）。 */
export function extPrefixesFromGrants(grants: readonly Pick<McpGrantItem, 'app'>[]): string[] {
  const out: string[] = []
  for (const g of grants) {
    const prefix = extPrefixOf(g.app)
    if (prefix && !out.includes(prefix)) out.push(prefix)
  }
  return out
}

export type TargetInfo =
  | { kind: 'all' }
  | { kind: 'app'; key: string; name: string; known: boolean }
  | { kind: 'ext'; prefix: string; name: string | null; known: boolean }

/** 列表 / 预览里的目标显示信息：应用名或外部服务名；名称列表缺失时回退为 key / 仅前缀，不拼原始 ext: 目标。 */
export function targetInfo(
  app: string | null | undefined,
  apps?: readonly Pick<AppItem, 'key' | 'name'>[],
  servers?: readonly Pick<FederationServer, 'prefix' | 'title'>[],
): TargetInfo {
  if (!app) return { kind: 'all' }
  if (isExtTarget(app)) {
    const prefix = extPrefixOf(app) ?? ''
    const server = servers?.find((s) => s.prefix === prefix)
    return { kind: 'ext', prefix, name: server?.title || null, known: !!server }
  }
  const found = apps?.find((a) => a.key === app)
  return { kind: 'app', key: app, name: found?.name || app, known: !!found }
}

export type TargetChoiceKind = 'all' | 'app' | 'ext' | 'manual'

export interface TargetChoice {
  /** 表单值：ALL_TARGET、应用 key、ext:<前缀> 或 MANUAL_TARGET。 */
  value: string
  kind: TargetChoiceKind
}

export interface TargetChoiceInput {
  role: McpRole
  apps?: readonly Pick<AppItem, 'key' | 'name' | 'status'>[] | undefined
  servers?: readonly Pick<FederationServer, 'prefix' | 'title'>[] | undefined
  knownExtPrefixes?: readonly string[] | undefined
  /** 是否允许「全部应用」（授权表单允许，有效权限预览不允许）。 */
  allowAll?: boolean | undefined
  /** 外部服务清单不可用（或分级管理员）时允许手填前缀。 */
  manualExt?: boolean | undefined
}

/**
 * 目标候选项（按角色限制与优雅降级）：
 * - 平台管理员：全部应用（可选）+ 未删除的应用 + 外部服务；
 * - 分级管理员（org_admin）：只有外部服务（来自已知前缀 / 可用的清单），不出现应用与「全部应用」；
 * - 外部服务清单不可用时追加「手填前缀」，仍可完成授权。
 */
export function targetChoices(input: TargetChoiceInput): TargetChoice[] {
  const out: TargetChoice[] = []
  const admin = input.role === 'all'
  if (admin && input.allowAll) out.push({ value: ALL_TARGET, kind: 'all' })
  if (admin) {
    for (const a of input.apps ?? []) if (a.status !== 'deleted') out.push({ value: a.key, kind: 'app' })
  }
  const seen = new Set<string>()
  for (const s of input.servers ?? []) {
    if (!EXT_PREFIX_RE.test(s.prefix) || seen.has(s.prefix)) continue
    seen.add(s.prefix)
    out.push({ value: `${EXT_TARGET_PREFIX}${s.prefix}`, kind: 'ext' })
  }
  for (const prefix of input.knownExtPrefixes ?? []) {
    if (!EXT_PREFIX_RE.test(prefix) || seen.has(prefix)) continue
    seen.add(prefix)
    out.push({ value: `${EXT_TARGET_PREFIX}${prefix}`, kind: 'ext' })
  }
  if (input.manualExt) out.push({ value: MANUAL_TARGET, kind: 'manual' })
  return out
}

export type ResolveTargetResult =
  | { ok: true; app?: string }
  | { ok: false; reason: 'missing' | 'invalidTarget' | 'invalidPrefix' }

/** 表单目标 → 后端的 app 字段（omitted 表示全部应用；手填前缀拼成 ext:<prefix>）。 */
export function resolveTarget(
  target: string | null | undefined,
  manualPrefix?: string | null,
  opts: { allowAll?: boolean } = {},
): ResolveTargetResult {
  if (target === undefined || target === null || target === '') return { ok: false, reason: 'missing' }
  if (target === ALL_TARGET) return opts.allowAll === false ? { ok: false, reason: 'invalidTarget' } : { ok: true }
  if (target === MANUAL_TARGET) {
    const prefix = (manualPrefix ?? '').trim()
    return EXT_PREFIX_RE.test(prefix)
      ? { ok: true, app: `${EXT_TARGET_PREFIX}${prefix}` }
      : { ok: false, reason: 'invalidPrefix' }
  }
  if (isExtTarget(target)) {
    return EXT_PREFIX_RE.test(target.slice(EXT_TARGET_PREFIX.length))
      ? { ok: true, app: target }
      : { ok: false, reason: 'invalidTarget' }
  }
  return APP_KEY_RE.test(target) ? { ok: true, app: target } : { ok: false, reason: 'invalidTarget' }
}

// ---------- tool_filter：解析、校验、摘要 ----------

/**
 * 解析工具名列表：支持标签（字符串数组）或逗号输入（英文 / 中文逗号、分号、换行分隔），
 * 去空白与重复。工具名内不允许空白，所以不在空白处拆分（让校验把它标成非法，而不是悄悄拆成多个）。
 */
export function parseToolList(input: string | readonly string[] | null | undefined): string[] {
  if (input === undefined || input === null) return []
  const parts = typeof input === 'string' ? [input] : input
  const out: string[] = []
  const seen = new Set<string>()
  for (const part of parts) {
    for (const raw of String(part).split(/[,，;；\n\r]+/)) {
      const name = raw.trim()
      if (name === '' || seen.has(name)) continue
      seen.add(name)
      out.push(name)
    }
  }
  return out
}

/** 规范化后的工具名（去重、排序），与后端 normalizeGrantToolNames 一致。 */
export function normalizeToolNames(input: string | readonly string[] | null | undefined): string[] {
  return parseToolList(input).sort()
}

/** 不合法的工具名条目：只能是能力 ID、MCP 工具名或外部工具键（字母数字与 _ . -，≤128 字符）。 */
export function invalidToolNames(input: string | readonly string[] | null | undefined): string[] {
  return parseToolList(input).filter((n) => n.length > 128 || !TOOL_NAME_RE.test(n))
}

export interface ToolFilterValue {
  allowEnabled?: boolean | undefined
  allow?: readonly string[] | null | undefined
  deny?: readonly string[] | null | undefined
}

export type ToolFilterSummary =
  | { kind: 'unlimited' }
  | { kind: 'noneAllowed' }
  | { kind: 'allow'; allow: number; deny: number }
  | { kind: 'deny'; deny: number }

/**
 * tool_filter 的摘要（列表与预览共用）：不限 / 不允许任何工具（白名单为空）/ 仅允许 N 个（并禁止 M 个）/ 禁止 N 个。
 * 注意 allow 为 [] 与 null 语义相反：[] 是「全部不允许」，不能显示成「不限」。
 */
export function toolFilterSummary(filter: ToolFilterValue | GrantToolFilter | null | undefined): ToolFilterSummary {
  if (!filter) return { kind: 'unlimited' }
  const allowPresent = filter.allow !== undefined && filter.allow !== null
  const allowCount = allowPresent ? (filter.allow as readonly string[]).length : 0
  const denyCount = (filter.deny ?? []).length
  if (allowPresent) {
    if (allowCount === 0) return { kind: 'noneAllowed' }
    return { kind: 'allow', allow: allowCount, deny: denyCount }
  }
  return denyCount > 0 ? { kind: 'deny', deny: denyCount } : { kind: 'unlimited' }
}

export type ToolFilterInputResult =
  | { ok: true; toolFilter?: { allow?: string[]; deny?: string[] } }
  | { ok: false; field: 'allow' | 'deny'; invalid: string[] }

/**
 * 高级折叠里的工具限制 → 提交用的 toolFilter：
 * - 未开启白名单：忽略 allow（仅提交 deny）；没有 deny 时整体省略（清除过滤）；
 * - 开启白名单：allow 原样提交（留空即 []，表示全部不允许）；
 * - 条目非法（空白 / 非法字符 / 超长）返回字段级错误。
 */
export function toolFilterInput(value: ToolFilterValue): ToolFilterInputResult {
  const allowEnabled = !!value.allowEnabled
  if (allowEnabled) {
    const invalid = invalidToolNames(value.allow ?? [])
    if (invalid.length > 0) return { ok: false, field: 'allow', invalid }
  }
  const invalidDeny = invalidToolNames(value.deny ?? [])
  if (invalidDeny.length > 0) return { ok: false, field: 'deny', invalid: invalidDeny }
  const allow = allowEnabled ? normalizeToolNames(value.allow ?? []) : undefined
  const deny = normalizeToolNames(value.deny ?? [])
  if (allow === undefined && deny.length === 0) return { ok: true }
  if (allow !== undefined) return { ok: true, toolFilter: deny.length > 0 ? { allow, deny } : { allow } }
  return { ok: true, toolFilter: { deny } }
}

// ---------- 授权表单 / 提交参数 ----------

export interface GrantDraft {
  subjectType?: GrantSubjectType | string | undefined
  subjectId?: string | undefined
  target?: string | undefined
  manualPrefix?: string | undefined
  template?: GrantTemplate | string | undefined
  includeSubDepartments?: boolean | undefined
  allowEnabled?: boolean | undefined
  allow?: readonly string[] | null | undefined
  deny?: readonly string[] | null | undefined
}

export type GrantField = 'subject' | 'target' | 'manualPrefix' | 'template' | 'allow' | 'deny'

export interface GrantInputError {
  field: GrantField
  invalid?: string[]
}

export type GrantSetInputResult = { ok: true; input: GrantSetInput } | { ok: false; errors: GrantInputError[] }

const GRANT_SUBJECT_TYPES: readonly GrantSubjectType[] = ['user', 'group', 'department']

export function isGrantSubjectType(v: unknown): v is GrantSubjectType {
  return typeof v === 'string' && (GRANT_SUBJECT_TYPES as readonly string[]).includes(v)
}

/**
 * 表单草稿 → platform.mcp.grant.set 的输入（字段校验 + 映射 maxStage / app / includeSubDepartments / toolFilter）。
 * 全部应用省略 app；部门主体才带 includeSubDepartments（false 也显式传，便于编辑时取消「包含下级」）。
 */
export function grantSetInput(draft: GrantDraft): GrantSetInputResult {
  const errors: GrantInputError[] = []
  const subjectType = draft.subjectType
  const subjectId = (draft.subjectId ?? '').trim()
  if (!isGrantSubjectType(subjectType) || subjectId === '') errors.push({ field: 'subject' })
  const maxStage = templateStage(draft.template)
  if (!maxStage) errors.push({ field: 'template' })
  const resolved = resolveTarget(draft.target, draft.manualPrefix)
  if (!resolved.ok) errors.push({ field: resolved.reason === 'invalidPrefix' ? 'manualPrefix' : 'target' })
  const filter = toolFilterInput({ allowEnabled: draft.allowEnabled, allow: draft.allow, deny: draft.deny })
  if (!filter.ok) errors.push({ field: filter.field, invalid: filter.invalid })
  if (!resolved.ok || !maxStage || !filter.ok || !isGrantSubjectType(subjectType) || subjectId === '') {
    return { ok: false, errors }
  }
  return {
    ok: true,
    input: {
      subjectType,
      subjectId,
      maxStage,
      ...(resolved.app ? { app: resolved.app } : {}),
      ...(subjectType === 'department' ? { includeSubDepartments: !!draft.includeSubDepartments } : {}),
      ...(filter.toolFilter ? { toolFilter: filter.toolFilter } : {}),
    },
  }
}

/** 编辑表单初值：列表项 → 模板、目标、包含下级、白名单开关与条目。 */
export interface GrantFormState {
  subjectType: GrantSubjectType
  subjectId: string | undefined
  target: string | undefined
  manualPrefix: string
  template: GrantTemplate
  includeSubDepartments: boolean
  allowEnabled: boolean
  allow: string[]
  deny: string[]
}

export function grantFormState(
  grant: McpGrantItem | null | undefined,
  defaults: { target?: string | undefined } = {},
): GrantFormState {
  if (!grant) {
    return {
      subjectType: 'user',
      subjectId: undefined,
      target: defaults.target,
      manualPrefix: '',
      template: 'readonly',
      includeSubDepartments: false,
      allowEnabled: false,
      allow: [],
      deny: [],
    }
  }
  const rawAllow = grant.toolFilter?.allow
  const rawDeny = grant.toolFilter?.deny
  const allow = Array.isArray(rawAllow) ? [...rawAllow] : []
  const deny = Array.isArray(rawDeny) ? [...rawDeny] : []
  return {
    subjectType: isGrantSubjectType(grant.subjectType) ? grant.subjectType : 'user',
    subjectId: grant.subjectId,
    target: grant.app ?? ALL_TARGET,
    manualPrefix: '',
    template: stageTemplate(grant.maxStage),
    includeSubDepartments: !!grant.includeSubDepartments,
    allowEnabled: Array.isArray(grant.toolFilter?.allow),
    allow,
    deny,
  }
}

// ---------- 有效权限预览 ----------

export interface EffectiveDraft {
  userId?: string | undefined
  target?: string | undefined
  manualPrefix?: string | undefined
  clientId?: string | undefined
}

export type EffectiveField = 'user' | 'target' | 'manualPrefix'

export type EffectiveInputResult = { ok: true; input: McpGrantEffectiveInput } | { ok: false; errors: EffectiveField[] }

/** 预览表单 → platform.mcp.grant.effective 的输入：{userId, app, clientId?}；必须选具体目标（不支持全部应用）。 */
export function effectiveInput(draft: EffectiveDraft): EffectiveInputResult {
  const errors: EffectiveField[] = []
  const userId = (draft.userId ?? '').trim()
  if (userId === '') errors.push('user')
  const resolved = resolveTarget(draft.target, draft.manualPrefix, { allowAll: false })
  if (!resolved.ok) errors.push(resolved.reason === 'invalidPrefix' ? 'manualPrefix' : 'target')
  if (!resolved.ok || userId === '') return { ok: false, errors }
  const clientId = (draft.clientId ?? '').trim()
  return {
    ok: true,
    input: { userId, app: resolved.app as string, ...(clientId ? { clientId } : {}) },
  }
}

const STAGE_ORDER: readonly McpStage[] = ['off', 'readonly', 'write_confirm', 'write']

function stageRank(stage: string | null | undefined): number {
  const i = STAGE_ORDER.indexOf(stage as McpStage)
  return Math.max(0, i)
}

/** 两个阶段取最严（较低）的一个；未知值按最严处理。 */
export function minStage(a: McpStage, b: McpStage): McpStage {
  return stageRank(a) <= stageRank(b) ? a : b
}

function normalizeStage(stage: string | null | undefined): McpStage | undefined {
  return STAGE_ORDER.includes(stage as McpStage) ? (stage as McpStage) : undefined
}

/**
 * 按后端规则计算生效阶段：min(应用阶段, 客户端策略阶段, 授权上限)。
 * 未给客户端（clientStage 为 null）与应用阶段缺失时不参与；外部服务目标只受授权约束。
 */
export function computeEffectiveStage(
  r: Pick<McpGrantEffectiveOutput, 'target' | 'appStage' | 'clientStage' | 'grantStage'>,
): McpStage {
  let out = normalizeStage(r.grantStage) ?? 'off'
  if (!isExtTarget(r.target)) {
    const appStage = normalizeStage(r.appStage)
    if (appStage) out = minStage(out, appStage)
    const clientStage = normalizeStage(r.clientStage)
    if (clientStage) out = minStage(out, clientStage)
  }
  return out
}

export type EffectiveLayerKey = 'app' | 'client' | 'grant'

export interface EffectiveLayer {
  key: EffectiveLayerKey
  stage: McpStage | null
  /** 该层是否参与限制（外部服务的应用 / 客户端层、未给客户端时的客户端层、未设置的层不参与）。 */
  applicable: boolean
  /** 是否与最终生效阶段并列最严（解释「为什么」）。 */
  strictest: boolean
}

export interface EffectiveAnalysis {
  targetKind: 'app' | 'ext'
  effective: McpStage
  layers: EffectiveLayer[]
  strictest: EffectiveLayerKey[]
  noMatches: boolean
}

/**
 * 有效权限预览的分析结果：最终生效阶段、三层各自的阶段与是否参与、哪些层最严（决定最终结果）、是否没有命中授权。
 * 不要求管理员心算三层 min：页面直接展示各层与「最严」标记，并列出命中的授权来源。
 */
export function analyzeEffective(r: McpGrantEffectiveOutput): EffectiveAnalysis {
  const targetKind = isExtTarget(r.target) ? 'ext' : 'app'
  const appStage = targetKind === 'app' ? (normalizeStage(r.appStage) ?? null) : null
  const clientStage = targetKind === 'app' ? (normalizeStage(r.clientStage) ?? null) : null
  const grantStage = normalizeStage(r.grantStage) ?? 'off'
  const effective = normalizeStage(r.effectiveStage) ?? computeEffectiveStage(r)
  const layers: EffectiveLayer[] = [
    { key: 'app', stage: appStage, applicable: appStage !== null, strictest: false },
    { key: 'client', stage: clientStage, applicable: clientStage !== null, strictest: false },
    { key: 'grant', stage: grantStage, applicable: true, strictest: false },
  ]
  const active = layers.filter((l) => l.applicable && l.stage !== null)
  let strictest = active.filter((l) => l.stage === effective).map((l) => l.key)
  if (strictest.length === 0) {
    // 兜底：结果与各层不一致时按三层公式重新找最严层，避免「最严」标记为空
    const computed = computeEffectiveStage({ target: r.target, appStage, clientStage, grantStage })
    strictest = active.filter((l) => l.stage === computed).map((l) => l.key)
    if (strictest.length === 0) strictest = ['grant']
  }
  const set = new Set(strictest)
  for (const l of layers) l.strictest = set.has(l.key)
  return {
    targetKind,
    effective,
    layers,
    strictest,
    // 不可见授权（平台级 / 范围外）也参与生效值合并：只有可见与不可见都没有时才是「没有命中任何授权」
    noMatches: (r.matches ?? []).length === 0 && (r.hiddenMatches ?? 0) === 0,
  }
}

// ---------- 能力调用与查询键 ----------

export const GRANTS_QUERY_KEY = ['platform.mcp.grant.list'] as const
export const FEDERATION_QUERY_KEY = ['platform.federation', 'list'] as const
export const EFFECTIVE_QUERY_KEY = 'platform.mcp.grant.effective'

/** 授权列表查询（platform.mcp.grant.list）。 */
export function grantsQuery(client: ApiCaller) {
  return {
    queryKey: GRANTS_QUERY_KEY,
    queryFn: async ({ signal }: { signal?: AbortSignal } = {}): Promise<McpGrantListOutput> =>
      client.call<McpGrantListOutput>('platform.mcp.grant.list', {}, { signal }),
  }
}

/**
 * 外部服务清单查询（platform.federation.list）：与外部服务页共用查询键与输出形状（{servers}）。
 * 仅 platform_admin 可调用（第 8.11 节）；分级管理员不发起该查询，页面降级为「已知前缀 + 手填前缀」。
 */
export function federationQuery(client: ApiCaller) {
  return {
    queryKey: FEDERATION_QUERY_KEY,
    queryFn: async ({ signal }: { signal?: AbortSignal } = {}): Promise<FederationListOutput> =>
      client.call<FederationListOutput>('platform.federation.list', {}, { signal }),
  }
}

export function effectiveQueryKey(input: McpGrantEffectiveInput): readonly [string, string, string, string] {
  return [EFFECTIVE_QUERY_KEY, input.userId, input.app, input.clientId ?? '']
}

/** 保存授权（platform.mcp.grant.set，显式 upsert 替换；428 人工确认由 api-client 的确认对话框负责）。 */
export async function saveGrant(
  client: ApiCaller,
  draft: GrantDraft,
  opts: { idempotencyKey?: string } = {},
): Promise<McpGrantItem> {
  const built = grantSetInput(draft)
  if (!built.ok) throw new Error('MCP 授权表单不完整')
  return client.call<McpGrantItem>('platform.mcp.grant.set', { ...built.input }, opts)
}

/** 删除授权（platform.mcp.grant.delete）。 */
export async function removeGrant(
  client: ApiCaller,
  id: string,
  opts: { idempotencyKey?: string } = {},
): Promise<McpGrantItem> {
  return client.call<McpGrantItem>('platform.mcp.grant.delete', { id }, opts)
}

/** 有效权限预览（platform.mcp.grant.effective）。 */
export async function previewEffective(
  client: ApiCaller,
  input: McpGrantEffectiveInput,
  opts: { signal?: AbortSignal } = {},
): Promise<McpGrantEffectiveOutput> {
  return client.call<McpGrantEffectiveOutput>(
    'platform.mcp.grant.effective',
    { ...input },
    opts.signal ? { signal: opts.signal } : {},
  )
}
