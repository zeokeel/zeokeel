// Skill 管理（/admin/skills）的纯逻辑与能力调用参数（platform.skill.*，第 20.4.4、10.13 节）。
import type { ApiClient } from '@zeokeel/api-client'
import { validSkillName } from './skillLogic.ts'

type Caller = Pick<ApiClient, 'call'>

export type SkillScopeLevel = 'builtin' | 'org' | 'department'

/** platform.skill.list 的项。 */
export interface SkillItem {
  id: string
  name: string
  version: number
  title: string
  scopeLevel: SkillScopeLevel | (string & {})
  ownerDeptId: string | null
  enabled: boolean
  createdBy: string
  updatedAt: string
}

export interface SkillGrant {
  subjectType: 'user' | 'group' | 'department' | (string & {})
  subjectId: string
  includeSubDepartments: boolean
}

export interface SkillDetail extends SkillItem {
  /** Skill YAML 原文（只读展示；不执行）。 */
  spec: string
  /** 当前有效分发（不含已撤回）。 */
  grants: SkillGrant[]
}

export interface SkillListOutput {
  items: SkillItem[]
  nextCursor?: string
}

export interface SkillScopeInput {
  level: SkillScopeLevel
  ownerDeptId?: string
}

export interface SkillInput {
  name: string
  spec: string
  scope: SkillScopeInput
}

export interface SkillGrantInput {
  skillId: string
  subjectType: string
  subjectId: string
  includeSubDepartments?: boolean
}

export interface SkillRevokeInput {
  skillId: string
  subjectType: string
  subjectId: string
}

export const SKILL_LIST_KEY = ['platform.skill.list'] as const
export const SKILL_GET_KEY = ['platform.skill.get'] as const

/** 详情查询键（技能 ID 维度）；写操作返回同形状的 Skill 详情，可直接写回该缓存。 */
export function skillDetailKey(id: string): readonly [string, string] {
  return [SKILL_GET_KEY[0], id]
}

// ---------- 权限与行操作 ----------

/** Skill 管理范围（由权限集 admin.skills 与管理范围 orgScope 得出，ADR-232）：all 全部、dept 所辖部门、none 只读。 */
export type SkillRole = 'all' | 'dept' | 'none'

/**
 * 能否管理该 Skill：平台管理员全部可管理；分级管理员只能管理所辖部门范围内的部门级 Skill；
 * 其他角色（只读可见的已分发 Skill）不可管理。
 */
export function skillRoleOf(canManage: boolean, scoped: boolean): SkillRole {
  if (!canManage) return 'none'
  return scoped ? 'dept' : 'all'
}

export function skillPermissions(
  role: SkillRole,
  item: Pick<SkillItem, 'scopeLevel' | 'ownerDeptId'>,
  scopeDepts?: ReadonlySet<string>,
): boolean {
  if (role === 'all') return true
  if (role !== 'dept') return false
  return item.scopeLevel === 'department' && !!item.ownerDeptId && !!scopeDepts?.has(item.ownerDeptId)
}

export type SkillRowAction = 'grants' | 'edit' | 'enable' | 'disable' | 'delete'

/** 行操作顺序：分发、编辑外露（最多 2 个），启停与删除进 "⋯"（删除在最后、危险确认）。不可管理时为空。 */
export function skillRowActions(enabled: boolean, manageable = true): SkillRowAction[] {
  if (!manageable) return []
  return ['grants', 'edit', enabled ? 'disable' : 'enable', 'delete']
}

// ---------- 表单：名称 / YAML / 范围 ----------

export interface SkillForm {
  name: string
  spec: string
  scopeLevel: SkillScopeLevel
  ownerDeptId?: string | undefined
}

export type SkillField = 'name' | 'spec' | 'scope'
export type SkillFormError = 'nameRequired' | 'nameInvalid' | 'specRequired' | 'ownerRequired' | 'scopeInvalid'

export type SkillFormResult =
  | { ok: true; input: SkillInput }
  | { ok: false; errors: Partial<Record<SkillField, SkillFormError>> }

function normalizeScopeLevel(level: string | null | undefined): SkillScopeLevel {
  return level === 'builtin' || level === 'org' || level === 'department' ? level : 'org'
}

/** 表单初值：新建默认范围（平台管理员 org / 分级管理员 department + 范围根部门）；编辑回填名称、YAML、范围。 */
export function skillFormState(
  item: SkillDetail | SkillItem | null | undefined,
  opts: { orgAdmin: boolean; defaultDeptId?: string | undefined },
): SkillForm {
  if (!item) {
    return {
      name: '',
      spec: '',
      scopeLevel: opts.orgAdmin ? 'department' : 'org',
      ownerDeptId: opts.orgAdmin ? opts.defaultDeptId : undefined,
    }
  }
  const withSpec = item as Partial<SkillDetail>
  return {
    name: item.name,
    spec: withSpec.spec ?? '',
    scopeLevel: normalizeScopeLevel(item.scopeLevel),
    ownerDeptId: item.ownerDeptId ?? undefined,
  }
}

/** 可选范围：平台管理员组织/部门（编辑内置版本时保留内置）；分级管理员仅部门。 */
export function skillScopeOptions(opts: { orgAdmin: boolean; editingLevel?: string | undefined }): SkillScopeLevel[] {
  if (opts.orgAdmin) return ['department']
  return opts.editingLevel === 'builtin' ? ['builtin', 'org', 'department'] : ['org', 'department']
}

/** 表单 → create / update 的输入（按 name 提交；update 会生成新版本）。文本不 trim YAML 原文。 */
export function skillFormInput(form: SkillForm, mode: 'create' | 'update'): SkillFormResult {
  const errors: Partial<Record<SkillField, SkillFormError>> = {}
  const name = form.name.trim()
  if (name === '') errors.name = 'nameRequired'
  else if (!validSkillName(name)) errors.name = 'nameInvalid'
  if (form.spec.trim() === '') errors.spec = 'specRequired'
  if (mode === 'create' && form.scopeLevel === 'builtin') errors.scope = 'scopeInvalid'
  const owner = (form.ownerDeptId ?? '').trim()
  if (form.scopeLevel === 'department' && owner === '') errors.scope = 'ownerRequired'
  if (Object.keys(errors).length > 0) return { ok: false, errors }
  return {
    ok: true,
    input: {
      name,
      spec: form.spec,
      scope:
        form.scopeLevel === 'department' ? { level: 'department', ownerDeptId: owner } : { level: form.scopeLevel },
    },
  }
}

// ---------- 分发 / 撤回参数 ----------

/** 分发输入：只有部门主体带 includeSubDepartments；用户 / 用户组不传该字段（后端对 true 会校验失败）。 */
export function skillGrantInput(
  skillId: string,
  subjectType: string,
  subjectId: string,
  includeSub: boolean,
): SkillGrantInput {
  return {
    skillId,
    subjectType,
    subjectId,
    ...(subjectType === 'department' ? { includeSubDepartments: includeSub } : {}),
  }
}

/** 撤回输入：按 skillId + subjectType + subjectId 定位，includeSubDepartments 不参与定位。 */
export function skillRevokeInput(
  skillId: string,
  grant: Pick<SkillGrant, 'subjectType' | 'subjectId'>,
): SkillRevokeInput {
  return { skillId, subjectType: grant.subjectType, subjectId: grant.subjectId }
}

// ---------- 能力调用参数 ----------

export function skillsQuery(client: Caller) {
  return {
    queryKey: SKILL_LIST_KEY,
    queryFn: async ({ signal }: { signal?: AbortSignal } = {}): Promise<SkillListOutput> =>
      client.call<SkillListOutput>('platform.skill.list', {}, { signal }),
  }
}

export async function fetchSkillDetail(
  client: Caller,
  id: string,
  opts: { signal?: AbortSignal } = {},
): Promise<SkillDetail> {
  return client.call<SkillDetail>('platform.skill.get', { id }, opts.signal ? { signal: opts.signal } : {})
}

export async function createSkill(
  client: Caller,
  input: SkillInput,
  opts: { idempotencyKey?: string } = {},
): Promise<SkillDetail> {
  return client.call<SkillDetail>('platform.skill.create', { ...input }, opts)
}

/** 更新 Skill：按 name 生成新版本（停用原启用版本并复制有效分发）。 */
export async function updateSkill(
  client: Caller,
  input: SkillInput,
  opts: { idempotencyKey?: string } = {},
): Promise<SkillDetail> {
  return client.call<SkillDetail>('platform.skill.update', { ...input }, opts)
}

export async function setSkillEnabled(
  client: Caller,
  id: string,
  enabled: boolean,
  opts: { idempotencyKey?: string } = {},
): Promise<SkillDetail> {
  return client.call<SkillDetail>(enabled ? 'platform.skill.enable' : 'platform.skill.disable', { id }, opts)
}

export async function deleteSkill(
  client: Caller,
  id: string,
  opts: { idempotencyKey?: string } = {},
): Promise<SkillDetail> {
  return client.call<SkillDetail>('platform.skill.delete', { id }, opts)
}

export async function grantSkill(
  client: Caller,
  input: SkillGrantInput,
  opts: { idempotencyKey?: string } = {},
): Promise<SkillDetail> {
  return client.call<SkillDetail>('platform.skill.grant', { ...input }, opts)
}

export async function revokeSkill(
  client: Caller,
  input: SkillRevokeInput,
  opts: { idempotencyKey?: string } = {},
): Promise<SkillDetail> {
  return client.call<SkillDetail>('platform.skill.revoke', { ...input }, opts)
}
