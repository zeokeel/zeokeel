import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  createSkill,
  deleteSkill,
  fetchSkillDetail,
  grantSkill,
  revokeSkill,
  SKILL_GET_KEY,
  SKILL_LIST_KEY,
  type SkillDetail,
  type SkillGrant,
  type SkillItem,
  setSkillEnabled,
  skillFormInput,
  skillFormState,
  skillGrantInput,
  skillPermissions,
  skillRevokeInput,
  skillRoleOf,
  skillRowActions,
  skillScopeOptions,
  skillsQuery,
  updateSkill,
} from './skillsAdmin.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fake(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  } as unknown as ApiClient
  return { client, calls }
}

const item = (over: Partial<SkillItem> = {}): SkillItem => ({
  id: 's1',
  name: 'contract-review',
  version: 1,
  title: '合同审核',
  scopeLevel: 'org',
  ownerDeptId: null,
  enabled: true,
  createdBy: 'u-admin',
  updatedAt: '2026-12-14T08:00:00Z',
  ...over,
})

const detail = (over: Partial<SkillDetail> = {}): SkillDetail => ({
  ...item(),
  spec: 'kind: Skill\nmetadata:\n  name: contract-review\n',
  grants: [],
  ...over,
})

describe('Skill 表单校验与提交参数', () => {
  it('新建：组织级 / 部门级 / 内置（仅编辑内置版本时）', () => {
    expect(skillFormInput({ name: ' contract-review ', spec: 'kind: Skill\n', scopeLevel: 'org' }, 'create')).toEqual({
      ok: true,
      input: { name: 'contract-review', spec: 'kind: Skill\n', scope: { level: 'org' } },
    })
    expect(
      skillFormInput(
        { name: 'dept-skill', spec: 'kind: Skill\n', scopeLevel: 'department', ownerDeptId: 'd1' },
        'create',
      ),
    ).toEqual({
      ok: true,
      input: { name: 'dept-skill', spec: 'kind: Skill\n', scope: { level: 'department', ownerDeptId: 'd1' } },
    })
    expect(skillFormInput({ name: 'x-skill', spec: 'kind: Skill\n', scopeLevel: 'builtin' }, 'update')).toEqual({
      ok: true,
      input: { name: 'x-skill', spec: 'kind: Skill\n', scope: { level: 'builtin' } },
    })
  })

  it('行内校验错误：名称必填/格式、YAML 必填、部门级必须选归属部门', () => {
    expect(skillFormInput({ name: ' ', spec: 'kind: Skill', scopeLevel: 'org' }, 'create')).toEqual({
      ok: false,
      errors: { name: 'nameRequired' },
    })
    expect(skillFormInput({ name: 'Bad Name', spec: 'kind: Skill', scopeLevel: 'org' }, 'create')).toEqual({
      ok: false,
      errors: { name: 'nameInvalid' },
    })
    expect(skillFormInput({ name: 'ok-skill', spec: '  ', scopeLevel: 'org' }, 'create')).toEqual({
      ok: false,
      errors: { spec: 'specRequired' },
    })
    expect(skillFormInput({ name: 'ok-skill', spec: 'kind: Skill', scopeLevel: 'department' }, 'create')).toEqual({
      ok: false,
      errors: { scope: 'ownerRequired' },
    })
  })

  it('表单初值：新建默认范围；编辑回填名称/范围/归属部门', () => {
    expect(skillFormState(null, { orgAdmin: false })).toEqual({
      name: '',
      spec: '',
      scopeLevel: 'org',
      ownerDeptId: undefined,
    })
    expect(skillFormState(null, { orgAdmin: true, defaultDeptId: 'd-root' })).toEqual({
      name: '',
      spec: '',
      scopeLevel: 'department',
      ownerDeptId: 'd-root',
    })
    expect(
      skillFormState(detail({ name: 'dept-skill', scopeLevel: 'department', ownerDeptId: 'd1', spec: 'kind: Skill' }), {
        orgAdmin: false,
      }),
    ).toEqual({
      name: 'dept-skill',
      spec: 'kind: Skill',
      scopeLevel: 'department',
      ownerDeptId: 'd1',
    })
    expect(skillFormState(detail({ scopeLevel: 'builtin', ownerDeptId: null }), { orgAdmin: false }).scopeLevel).toBe(
      'builtin',
    )
  })

  it('范围选项：平台管理员组织/部门（编辑内置时含内置）；分级管理员仅部门', () => {
    expect(skillScopeOptions({ orgAdmin: false })).toEqual(['org', 'department'])
    expect(skillScopeOptions({ orgAdmin: false, editingLevel: 'builtin' })).toEqual(['builtin', 'org', 'department'])
    expect(skillScopeOptions({ orgAdmin: true, editingLevel: 'department' })).toEqual(['department'])
    expect(skillScopeOptions({ orgAdmin: true })).toEqual(['department'])
  })
})

describe('Skill 权限与行操作（可见性 / 可管理性）', () => {
  it('platform_admin 可管理全部；org_admin 仅可管理所辖部门内的部门级 Skill；其他角色不可管理', () => {
    expect(skillPermissions('all', { scopeLevel: 'builtin', ownerDeptId: null })).toBe(true)
    expect(skillPermissions('all', { scopeLevel: 'org', ownerDeptId: null })).toBe(true)
    expect(skillPermissions('all', { scopeLevel: 'department', ownerDeptId: 'd-other' })).toBe(true)
    expect(skillPermissions('dept', { scopeLevel: 'department', ownerDeptId: 'd1' }, new Set(['d1', 'd2']))).toBe(true)
    expect(skillPermissions('dept', { scopeLevel: 'department', ownerDeptId: 'd-other' }, new Set(['d1']))).toBe(false)
    expect(skillPermissions('dept', { scopeLevel: 'org', ownerDeptId: null }, new Set(['d1']))).toBe(false)
    expect(skillPermissions('dept', { scopeLevel: 'builtin', ownerDeptId: null }, new Set(['d1']))).toBe(false)
    expect(skillPermissions('dept', { scopeLevel: 'department', ownerDeptId: null }, new Set(['d1']))).toBe(false)
    expect(skillRoleOf(true, false)).toBe('all')
    expect(skillRoleOf(true, true)).toBe('dept')
    expect(skillRoleOf(false, false)).toBe('none')
    expect(skillPermissions('none', { scopeLevel: 'department', ownerDeptId: 'd1' }, new Set(['d1']))).toBe(false)
  })

  it('行操作：启用时"停用"，停用时"启用"；删除在最后；不可管理时没有操作', () => {
    expect(skillRowActions(true)).toEqual(['grants', 'edit', 'disable', 'delete'])
    expect(skillRowActions(false)).toEqual(['grants', 'edit', 'enable', 'delete'])
    expect(skillRowActions(true, false)).toEqual([])
    expect(skillRowActions(false, false)).toEqual([])
  })
})

describe('Skill 分发 / 撤回参数', () => {
  it('grant：部门可带 includeSubDepartments；用户/用户组不传该字段；撤回不带 includeSubDepartments', () => {
    expect(skillGrantInput('s1', 'department', 'd1', true)).toEqual({
      skillId: 's1',
      subjectType: 'department',
      subjectId: 'd1',
      includeSubDepartments: true,
    })
    expect(skillGrantInput('s1', 'department', 'd1', false)).toEqual({
      skillId: 's1',
      subjectType: 'department',
      subjectId: 'd1',
      includeSubDepartments: false,
    })
    expect(skillGrantInput('s1', 'user', 'u1', true)).toEqual({ skillId: 's1', subjectType: 'user', subjectId: 'u1' })
    expect(skillGrantInput('s1', 'group', 'g1', false)).toEqual({
      skillId: 's1',
      subjectType: 'group',
      subjectId: 'g1',
    })
    const deptGrant: SkillGrant = { subjectType: 'department', subjectId: 'd1', includeSubDepartments: true }
    expect(skillRevokeInput('s1', deptGrant)).toEqual({
      skillId: 's1',
      subjectType: 'department',
      subjectId: 'd1',
    })
  })
})

describe('Skill 能力调用参数（platform.skill.*）', () => {
  it('列表与详情查询', async () => {
    const { client, calls } = fake({
      'platform.skill.list': () => ({ items: [item()] }),
      'platform.skill.get': () => detail(),
    })
    const q = skillsQuery(client)
    expect(q.queryKey).toEqual(SKILL_LIST_KEY)
    expect((await q.queryFn({})).items).toHaveLength(1)
    expect(await fetchSkillDetail(client, 's1')).toMatchObject({ id: 's1' })
    expect(calls.map((c) => c.cap)).toEqual(['platform.skill.list', 'platform.skill.get'])
    expect(calls[1]?.args).toEqual({ id: 's1' })
    expect(SKILL_GET_KEY).toEqual(['platform.skill.get'])
  })

  it('create / update：带幂等键；update 按 name（生成新版本）', async () => {
    const { client, calls } = fake({
      'platform.skill.create': () => detail({ version: 1 }),
      'platform.skill.update': () => detail({ version: 2 }),
    })
    await createSkill(
      client,
      { name: 'contract-review', spec: 'kind: Skill\n', scope: { level: 'org' } },
      { idempotencyKey: 'k1' },
    )
    await updateSkill(
      client,
      { name: 'contract-review', spec: 'kind: Skill\n', scope: { level: 'department', ownerDeptId: 'd1' } },
      { idempotencyKey: 'k2' },
    )
    expect(calls).toEqual([
      {
        cap: 'platform.skill.create',
        args: { name: 'contract-review', spec: 'kind: Skill\n', scope: { level: 'org' } },
        opts: { idempotencyKey: 'k1' },
      },
      {
        cap: 'platform.skill.update',
        args: { name: 'contract-review', spec: 'kind: Skill\n', scope: { level: 'department', ownerDeptId: 'd1' } },
        opts: { idempotencyKey: 'k2' },
      },
    ])
  })

  it('enable / disable / delete：{id} + 幂等键', async () => {
    const { client, calls } = fake({
      'platform.skill.enable': () => detail({ enabled: true }),
      'platform.skill.disable': () => detail({ enabled: false }),
      'platform.skill.delete': () => detail({ enabled: false }),
    })
    await setSkillEnabled(client, 's1', true, { idempotencyKey: 'k1' })
    await setSkillEnabled(client, 's1', false, { idempotencyKey: 'k2' })
    await deleteSkill(client, 's1', { idempotencyKey: 'k3' })
    expect(calls).toEqual([
      { cap: 'platform.skill.enable', args: { id: 's1' }, opts: { idempotencyKey: 'k1' } },
      { cap: 'platform.skill.disable', args: { id: 's1' }, opts: { idempotencyKey: 'k2' } },
      { cap: 'platform.skill.delete', args: { id: 's1' }, opts: { idempotencyKey: 'k3' } },
    ])
  })

  it('grant / revoke：参数与幂等键；输出为 Skill 详情（含最新 grants）', async () => {
    const { client, calls } = fake({
      'platform.skill.grant': () =>
        detail({ grants: [{ subjectType: 'user', subjectId: 'u1', includeSubDepartments: false }] }),
      'platform.skill.revoke': () => detail({ grants: [] }),
    })
    const granted = await grantSkill(
      client,
      { skillId: 's1', subjectType: 'user', subjectId: 'u1' },
      { idempotencyKey: 'k1' },
    )
    expect(granted.grants).toHaveLength(1)
    await revokeSkill(client, { skillId: 's1', subjectType: 'user', subjectId: 'u1' }, { idempotencyKey: 'k2' })
    expect(calls).toEqual([
      {
        cap: 'platform.skill.grant',
        args: { skillId: 's1', subjectType: 'user', subjectId: 'u1' },
        opts: { idempotencyKey: 'k1' },
      },
      {
        cap: 'platform.skill.revoke',
        args: { skillId: 's1', subjectType: 'user', subjectId: 'u1' },
        opts: { idempotencyKey: 'k2' },
      },
    ])
  })
})
