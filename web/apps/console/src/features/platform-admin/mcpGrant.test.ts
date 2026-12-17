import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  ALL_TARGET,
  analyzeEffective,
  computeEffectiveStage,
  EFFECTIVE_QUERY_KEY,
  effectiveInput,
  effectiveQueryKey,
  extPrefixesFromGrants,
  extPrefixOf,
  FEDERATION_QUERY_KEY,
  federationQuery,
  GRANT_TEMPLATES,
  GRANTS_QUERY_KEY,
  grantFormState,
  grantSetInput,
  grantsQuery,
  invalidToolNames,
  isExtTarget,
  MANUAL_TARGET,
  type McpGrantEffectiveOutput,
  type McpGrantItem,
  mcpRole,
  minStage,
  normalizeToolNames,
  parseToolList,
  previewEffective,
  removeGrant,
  resolveTarget,
  saveGrant,
  stageTemplate,
  stageTone,
  targetChoices,
  targetInfo,
  templateStage,
  toolFilterInput,
  toolFilterSummary,
} from './mcpGrant.ts'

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

const grant = (over: Partial<McpGrantItem> = {}): McpGrantItem => ({
  id: 'g1',
  subjectType: 'user',
  subjectId: 'u1',
  subjectName: '张三',
  includeSubDepartments: false,
  app: 'crm',
  maxStage: 'readonly',
  toolFilter: null,
  createdBy: 'admin',
  createdAt: '2026-12-14T08:00:00Z',
  ...over,
})

const effective = (over: Partial<McpGrantEffectiveOutput> = {}): McpGrantEffectiveOutput => ({
  userId: 'u1',
  target: 'crm',
  appStage: 'write',
  appStatus: 'active',
  clientStage: null,
  clientPolicyApplied: false,
  grantStage: 'readonly',
  effectiveStage: 'readonly',
  allow: null,
  deny: [],
  hiddenMatches: 0,
  matches: [grant()],
  ...over,
})

const server = (prefix: string, title: string) => ({ prefix, title, status: 'active' })
const app = (key: string, name: string, status = 'active') => ({ key, name, status })

describe('MCP 授权模板（模板 ↔ maxStage）', () => {
  it('模板顺序为 只读 / 写需确认 / 可写入 / 禁止，各自映射到 maxStage', () => {
    expect(GRANT_TEMPLATES).toEqual(['readonly', 'confirm', 'write', 'forbid'])
    expect(GRANT_TEMPLATES.map(templateStage)).toEqual(['readonly', 'write_confirm', 'write', 'off'])
    expect(templateStage('forbid')).toBe('off')
    expect(templateStage('unknown')).toBeUndefined()
    expect(templateStage(undefined)).toBeUndefined()
  })

  it('grant 的 maxStage 反查模板，四个阶段可往返；未知阶段按最安全的 "禁止" 处理', () => {
    expect(stageTemplate('off')).toBe('forbid')
    expect(stageTemplate('readonly')).toBe('readonly')
    expect(stageTemplate('write_confirm')).toBe('confirm')
    expect(stageTemplate('write')).toBe('write')
    expect(stageTemplate('whatever')).toBe('forbid')
    expect(stageTemplate(undefined)).toBe('forbid')
    for (const t of GRANT_TEMPLATES) expect(stageTemplate(templateStage(t) as string)).toBe(t)
  })

  it('阶段的语义色调：禁止为失败色、只读为一般标记、写需确认警告、可写入成功', () => {
    expect(stageTone('off')).toBe('error')
    expect(stageTone('readonly')).toBe('processing')
    expect(stageTone('write_confirm')).toBe('warning')
    expect(stageTone('write')).toBe('success')
    expect(stageTone('nope')).toBe('neutral')
  })
})

describe('目标识别与显示（应用 / 全部应用 / 外部服务）', () => {
  const apps = [app('crm', '客户管理'), app('oa', '办公')]
  const servers = [server('github', 'GitHub'), server('slack', 'Slack')]

  it('targetInfo：全部应用、应用名、外部服务名；列表缺失时优雅回退', () => {
    expect(targetInfo(null, apps, servers)).toEqual({ kind: 'all' })
    expect(targetInfo(undefined, apps, servers)).toEqual({ kind: 'all' })
    expect(targetInfo('crm', apps, servers)).toEqual({ kind: 'app', key: 'crm', name: '客户管理', known: true })
    expect(targetInfo('unknown', apps, servers)).toEqual({
      kind: 'app',
      key: 'unknown',
      name: 'unknown',
      known: false,
    })
    expect(targetInfo('ext:github', apps, servers)).toEqual({
      kind: 'ext',
      prefix: 'github',
      name: 'GitHub',
      known: true,
    })
    // 外部服务清单不可用时只有前缀，名称由页面用业务文案回落（不展示原始 ext: 目标）
    expect(targetInfo('ext:ghost', apps, servers)).toEqual({ kind: 'ext', prefix: 'ghost', name: null, known: false })
  })

  it('isExtTarget / extPrefixOf', () => {
    expect(isExtTarget('ext:github')).toBe(true)
    expect(isExtTarget('crm')).toBe(false)
    expect(isExtTarget(null)).toBe(false)
    expect(extPrefixOf('ext:github')).toBe('github')
    expect(extPrefixOf('crm')).toBeUndefined()
  })

  it('extPrefixesFromGrants：从已有授权推出已知外部服务前缀（去重，忽略应用与全局）', () => {
    expect(
      extPrefixesFromGrants([
        grant({ id: 'a', app: 'ext:github' }),
        grant({ id: 'b', app: 'crm' }),
        grant({ id: 'c', app: 'ext:slack' }),
        grant({ id: 'd', app: 'ext:github' }),
        grant({ id: 'e', app: null }),
      ]),
    ).toEqual(['github', 'slack'])
    expect(extPrefixesFromGrants([])).toEqual([])
  })

  it('resolveTarget：全部应用、应用 key、外部服务、手填前缀与非法输入', () => {
    expect(resolveTarget(ALL_TARGET)).toEqual({ ok: true })
    expect(resolveTarget('crm')).toEqual({ ok: true, app: 'crm' })
    expect(resolveTarget('ext:github')).toEqual({ ok: true, app: 'ext:github' })
    expect(resolveTarget(MANUAL_TARGET, ' gh ')).toEqual({ ok: true, app: 'ext:gh' })
    expect(resolveTarget(undefined)).toEqual({ ok: false, reason: 'missing' })
    expect(resolveTarget('')).toEqual({ ok: false, reason: 'missing' })
    expect(resolveTarget('Bad App')).toEqual({ ok: false, reason: 'invalidTarget' })
    expect(resolveTarget('ext:Bad')).toEqual({ ok: false, reason: 'invalidTarget' })
    expect(resolveTarget(MANUAL_TARGET, '')).toEqual({ ok: false, reason: 'invalidPrefix' })
    expect(resolveTarget(MANUAL_TARGET, 'Gh')).toEqual({ ok: false, reason: 'invalidPrefix' })
    expect(resolveTarget(MANUAL_TARGET, 'github-service')).toEqual({ ok: false, reason: 'invalidPrefix' })
    // 有效预览不允许「全部应用」：必须是一个具体目标
    expect(resolveTarget(ALL_TARGET, '', { allowAll: false })).toEqual({ ok: false, reason: 'invalidTarget' })
  })
})

describe('目标候选项（角色限制与优雅降级）', () => {
  const apps = [app('crm', '客户管理'), app('oa', '办公'), app('old', '旧应用', 'deleted')]
  const servers = [server('github', 'GitHub')]

  it('平台管理员：全部应用 + 应用（排除已删除）+ 外部服务；完整清单可用时不提供手填', () => {
    const choices = targetChoices({
      role: 'all',
      apps,
      servers,
      knownExtPrefixes: ['github', 'slack'],
      allowAll: true,
      manualExt: false,
    })
    expect(choices).toEqual([
      { value: ALL_TARGET, kind: 'all' },
      { value: 'crm', kind: 'app' },
      { value: 'oa', kind: 'app' },
      { value: 'ext:github', kind: 'ext' },
      { value: 'ext:slack', kind: 'ext' },
    ])
  })

  it('平台管理员预览：不允许「全部应用」，其余不变', () => {
    const choices = targetChoices({ role: 'all', apps, servers, allowAll: false })
    expect(choices.map((c) => c.value)).toEqual(['crm', 'oa', 'ext:github'])
  })

  it('平台管理员清单读取失败：退回已知外部服务前缀 + 手填前缀', () => {
    const choices = targetChoices({
      role: 'all',
      apps,
      servers: [],
      knownExtPrefixes: ['ghost'],
      allowAll: true,
      manualExt: true,
    })
    expect(choices.map((c) => c.value)).toEqual([ALL_TARGET, 'crm', 'oa', 'ext:ghost', MANUAL_TARGET])
    expect(choices.at(-1)?.kind).toBe('manual')
  })

  it('分级管理员（org_admin）只能选外部服务：没有应用与「全部应用」，可用手填前缀', () => {
    const choices = targetChoices({
      role: 'ext',
      apps,
      servers: [],
      knownExtPrefixes: ['github'],
      allowAll: true,
      manualExt: true,
    })
    expect(choices).toEqual([
      { value: 'ext:github', kind: 'ext' },
      { value: MANUAL_TARGET, kind: 'manual' },
    ])
    expect(targetChoices({ role: 'ext', apps, servers, allowAll: true, manualExt: true })).toEqual([
      { value: 'ext:github', kind: 'ext' },
      { value: MANUAL_TARGET, kind: 'manual' },
    ])
    expect(targetChoices({ role: 'ext', apps, manualExt: true })).toEqual([{ value: MANUAL_TARGET, kind: 'manual' }])
  })

  it('mcpRole：权限集 mcpAccess = all 才管理全部，其余（ext、none、未加载）按只管外部服务处理', () => {
    expect(mcpRole('all')).toBe('all')
    expect(mcpRole('ext')).toBe('ext')
    expect(mcpRole('none')).toBe('ext')
    expect(mcpRole(undefined)).toBe('ext')
  })
})

describe('tool_filter 解析、校验与摘要', () => {
  it('parseToolList：逗号 / 中文逗号 / 换行分隔，去空白与重复；单词内的空格不会被悄悄拆开', () => {
    expect(parseToolList('crm.x.read, crm.x.create\n crm.x.read')).toEqual(['crm.x.read', 'crm.x.create'])
    expect(parseToolList(['a,b', ' c ', 'b'])).toEqual(['a', 'b', 'c'])
    expect(parseToolList('a，b；c')).toEqual(['a', 'b', 'c'])
    expect(parseToolList('bad name, ok')).toEqual(['bad name', 'ok'])
    expect(parseToolList(undefined)).toEqual([])
  })

  it('normalizeToolNames 去重并排序；invalidToolNames 找出非法条目（空白 / 非法字符 / 超长）', () => {
    expect(normalizeToolNames([' b ', 'a', 'b'])).toEqual(['a', 'b'])
    expect(normalizeToolNames(['b,a', 'c'])).toEqual(['a', 'b', 'c'])
    const long = 'x'.repeat(129)
    expect(invalidToolNames(['ok.name', 'bad name', 'a/b', long, 'a:b'])).toEqual(['bad name', 'a/b', long, 'a:b'])
    expect(invalidToolNames(['crm.opportunity.delete', 'ext_tool-1'])).toEqual([])
  })

  it('toolFilterSummary：不限 / 不允许任何工具 / 仅允许 N 个 / 禁止 N 个 / 两者都有', () => {
    expect(toolFilterSummary(null)).toEqual({ kind: 'unlimited' })
    expect(toolFilterSummary(undefined)).toEqual({ kind: 'unlimited' })
    expect(toolFilterSummary({})).toEqual({ kind: 'unlimited' })
    expect(toolFilterSummary({ deny: [] })).toEqual({ kind: 'unlimited' })
    expect(toolFilterSummary({ allow: [], deny: [] })).toEqual({ kind: 'noneAllowed' })
    expect(toolFilterSummary({ allow: [], deny: ['x'] })).toEqual({ kind: 'noneAllowed' })
    expect(toolFilterSummary({ allow: ['a', 'b'], deny: [] })).toEqual({ kind: 'allow', allow: 2, deny: 0 })
    expect(toolFilterSummary({ allow: ['a'], deny: ['b', 'c'] })).toEqual({ kind: 'allow', allow: 1, deny: 2 })
    expect(toolFilterSummary({ deny: ['x'] })).toEqual({ kind: 'deny', deny: 1 })
  })

  it('toolFilterInput：白名单未开启时忽略 allow；开启后留空表示全部不允许', () => {
    expect(toolFilterInput({ allowEnabled: false, allow: ['a'], deny: [] })).toEqual({ ok: true })
    expect(toolFilterInput({ allowEnabled: false, deny: ['crm.x.delete'] })).toEqual({
      ok: true,
      toolFilter: { deny: ['crm.x.delete'] },
    })
    expect(toolFilterInput({ allowEnabled: true, allow: [], deny: [] })).toEqual({
      ok: true,
      toolFilter: { allow: [] },
    })
    expect(toolFilterInput({ allowEnabled: true, allow: ['b', 'a', 'a'], deny: [] })).toEqual({
      ok: true,
      toolFilter: { allow: ['a', 'b'] },
    })
    expect(toolFilterInput({ allowEnabled: true, allow: ['a'], deny: ['b'] })).toEqual({
      ok: true,
      toolFilter: { allow: ['a'], deny: ['b'] },
    })
    expect(toolFilterInput({ allowEnabled: true, allow: ['a,b'], deny: [] })).toEqual({
      ok: true,
      toolFilter: { allow: ['a', 'b'] },
    })
  })

  it('toolFilterInput：非法条目按 allow / deny 报错', () => {
    expect(toolFilterInput({ allowEnabled: true, allow: ['bad name'], deny: [] })).toEqual({
      ok: false,
      field: 'allow',
      invalid: ['bad name'],
    })
    expect(toolFilterInput({ allowEnabled: false, allow: ['bad name'], deny: [] })).toEqual({ ok: true })
    expect(toolFilterInput({ deny: ['bad/name'] })).toEqual({ ok: false, field: 'deny', invalid: ['bad/name'] })
  })
})

describe('grantSetInput（platform.mcp.grant.set 的提交参数）', () => {
  const base = { subjectType: 'user' as const, subjectId: 'u1', target: 'crm', template: 'readonly' as const }

  it('用户 + 应用 + 只读：不传 includeSubDepartments 与 toolFilter', () => {
    const r = grantSetInput(base)
    expect(r).toEqual({
      ok: true,
      input: { subjectType: 'user', subjectId: 'u1', app: 'crm', maxStage: 'readonly' },
    })
    if (r.ok) {
      expect('includeSubDepartments' in r.input).toBe(false)
      expect('toolFilter' in r.input).toBe(false)
    }
  })

  it('用户组 + 全部应用：省略 app；模板映射为 maxStage', () => {
    expect(grantSetInput({ subjectType: 'group', subjectId: 'g1', target: ALL_TARGET, template: 'confirm' })).toEqual({
      ok: true,
      input: { subjectType: 'group', subjectId: 'g1', maxStage: 'write_confirm' },
    })
  })

  it('部门 + 包含下级部门 + 可写入 + 禁止部分工具', () => {
    expect(
      grantSetInput({
        subjectType: 'department',
        subjectId: 'd1',
        target: 'crm',
        template: 'write',
        includeSubDepartments: true,
        allowEnabled: false,
        allow: [],
        deny: ['crm.opportunity.delete'],
      }),
    ).toEqual({
      ok: true,
      input: {
        subjectType: 'department',
        subjectId: 'd1',
        app: 'crm',
        maxStage: 'write',
        includeSubDepartments: true,
        toolFilter: { deny: ['crm.opportunity.delete'] },
      },
    })
  })

  it('部门不包含下级时显式传 false；禁止模板映射为 off', () => {
    expect(
      grantSetInput({
        subjectType: 'department',
        subjectId: 'd1',
        target: 'ext:github',
        template: 'forbid',
        includeSubDepartments: false,
      }),
    ).toEqual({
      ok: true,
      input: {
        subjectType: 'department',
        subjectId: 'd1',
        app: 'ext:github',
        maxStage: 'off',
        includeSubDepartments: false,
      },
    })
  })

  it('手填外部服务前缀 → ext:<prefix>；白名单留空 → allow: []（全部不允许）', () => {
    expect(
      grantSetInput({
        subjectType: 'user',
        subjectId: 'u1',
        target: MANUAL_TARGET,
        manualPrefix: ' gh ',
        template: 'readonly',
        allowEnabled: true,
        allow: [],
        deny: [],
      }),
    ).toEqual({
      ok: true,
      input: {
        subjectType: 'user',
        subjectId: 'u1',
        app: 'ext:gh',
        maxStage: 'readonly',
        toolFilter: { allow: [] },
      },
    })
  })

  it('缺少必填项或输入非法时给出字段级错误，不产出提交参数', () => {
    expect(grantSetInput({ ...base, subjectId: ' ' })).toEqual({
      ok: false,
      errors: [{ field: 'subject' }],
    })
    expect(grantSetInput({ ...base, target: undefined })).toEqual({ ok: false, errors: [{ field: 'target' }] })
    expect(grantSetInput({ ...base, target: MANUAL_TARGET, manualPrefix: 'Bad' })).toEqual({
      ok: false,
      errors: [{ field: 'manualPrefix' }],
    })
    expect(grantSetInput({ ...base, template: 'nope' as never })).toEqual({
      ok: false,
      errors: [{ field: 'template' }],
    })
    expect(grantSetInput({ ...base, allowEnabled: true, allow: ['bad/name'], deny: [] })).toEqual({
      ok: false,
      errors: [{ field: 'allow', invalid: ['bad/name'] }],
    })
    expect(grantSetInput({ ...base, deny: ['bad name'] })).toEqual({
      ok: false,
      errors: [{ field: 'deny', invalid: ['bad name'] }],
    })
  })
})

describe('grantFormState（列表项 → 编辑表单初值）', () => {
  it('新建：默认只读模板、用户主体、关闭高级过滤', () => {
    expect(grantFormState(null)).toEqual({
      subjectType: 'user',
      subjectId: undefined,
      target: undefined,
      manualPrefix: '',
      template: 'readonly',
      includeSubDepartments: false,
      allowEnabled: false,
      allow: [],
      deny: [],
    })
    expect(grantFormState(null, { target: MANUAL_TARGET }).target).toBe(MANUAL_TARGET)
  })

  it('编辑：maxStage → 模板，app → 目标（null 为全部应用），toolFilter → 白名单开关与条目', () => {
    expect(
      grantFormState(
        grant({
          subjectType: 'user',
          subjectId: 'u1',
          app: 'crm',
          maxStage: 'write',
          toolFilter: { allow: ['a', 'b'], deny: ['c'] },
        }),
      ),
    ).toEqual({
      subjectType: 'user',
      subjectId: 'u1',
      target: 'crm',
      manualPrefix: '',
      template: 'write',
      includeSubDepartments: false,
      allowEnabled: true,
      allow: ['a', 'b'],
      deny: ['c'],
    })
    expect(
      grantFormState(
        grant({
          subjectType: 'department',
          subjectId: 'd1',
          app: null,
          maxStage: 'write_confirm',
          includeSubDepartments: true,
          toolFilter: null,
        }),
      ),
    ).toEqual({
      subjectType: 'department',
      subjectId: 'd1',
      target: ALL_TARGET,
      manualPrefix: '',
      template: 'confirm',
      includeSubDepartments: true,
      allowEnabled: false,
      allow: [],
      deny: [],
    })
    // allow: [] 保留为"开启白名单且为空"，不能静默退回不限
    const emptyAllow = grantFormState(grant({ app: 'ext:github', maxStage: 'off', toolFilter: { allow: [] } }))
    expect(emptyAllow.target).toBe('ext:github')
    expect(emptyAllow.template).toBe('forbid')
    expect(emptyAllow.allowEnabled).toBe(true)
    expect(emptyAllow.allow).toEqual([])
  })
})

describe('有效权限预览（platform.mcp.grant.effective 的输入与三层最严分析）', () => {
  it('effectiveInput：{userId, app, clientId?}，clientId 可选且去空白；支持 ext 与手填前缀', () => {
    expect(effectiveInput({ userId: ' u1 ', target: 'crm' })).toEqual({
      ok: true,
      input: { userId: 'u1', app: 'crm' },
    })
    expect(effectiveInput({ userId: 'u1', target: 'crm', clientId: ' agent-x ' })).toEqual({
      ok: true,
      input: { userId: 'u1', app: 'crm', clientId: 'agent-x' },
    })
    expect(effectiveInput({ userId: 'u1', target: 'crm', clientId: '  ' })).toEqual({
      ok: true,
      input: { userId: 'u1', app: 'crm' },
    })
    expect(effectiveInput({ userId: 'u1', target: 'ext:github' })).toEqual({
      ok: true,
      input: { userId: 'u1', app: 'ext:github' },
    })
    expect(effectiveInput({ userId: 'u1', target: MANUAL_TARGET, manualPrefix: 'gh' })).toEqual({
      ok: true,
      input: { userId: 'u1', app: 'ext:gh' },
    })
  })

  it('effectiveInput：缺用户 / 目标、全部应用、非法前缀都报字段级错误', () => {
    expect(effectiveInput({ target: 'crm' })).toEqual({ ok: false, errors: ['user'] })
    expect(effectiveInput({ userId: 'u1' })).toEqual({ ok: false, errors: ['target'] })
    expect(effectiveInput({ userId: 'u1', target: ALL_TARGET })).toEqual({ ok: false, errors: ['target'] })
    expect(effectiveInput({ userId: 'u1', target: MANUAL_TARGET, manualPrefix: 'Bad' })).toEqual({
      ok: false,
      errors: ['manualPrefix'],
    })
  })

  it('minStage / computeEffectiveStage：三层取最严；未给客户端不计入；ext 只看授权', () => {
    expect(minStage('write', 'readonly')).toBe('readonly')
    expect(minStage('readonly', 'write')).toBe('readonly')
    expect(minStage('write_confirm', 'write_confirm')).toBe('write_confirm')
    expect(minStage('off', 'write')).toBe('off')
    expect(computeEffectiveStage(effective({ appStage: 'write', clientStage: null, grantStage: 'readonly' }))).toBe(
      'readonly',
    )
    expect(
      computeEffectiveStage(effective({ appStage: 'write', clientStage: 'write_confirm', grantStage: 'write' })),
    ).toBe('write_confirm')
    expect(computeEffectiveStage(effective({ appStage: 'off', clientStage: 'write', grantStage: 'write' }))).toBe('off')
    expect(computeEffectiveStage(effective({ appStage: 'write', clientStage: 'off', grantStage: 'write' }))).toBe('off')
    // 外部服务只受授权约束（即使结果里意外带了 appStage / clientStage 也不参与）
    expect(
      computeEffectiveStage(
        effective({
          target: 'ext:github',
          appStage: 'off',
          clientStage: 'off',
          grantStage: 'write',
          effectiveStage: 'write',
        }),
      ),
    ).toBe('write')
    // 无任何约束时保持授权层
    expect(computeEffectiveStage(effective({ appStage: null, clientStage: null, grantStage: 'write' }))).toBe('write')
  })

  it('analyzeEffective：应用目标，授权上限最严时由 grant 层决定；未给客户端不参与', () => {
    const a = analyzeEffective(
      effective({ appStage: 'write', clientStage: null, grantStage: 'readonly', effectiveStage: 'readonly' }),
    )
    expect(a).toEqual({
      targetKind: 'app',
      effective: 'readonly',
      layers: [
        { key: 'app', stage: 'write', applicable: true, strictest: false },
        { key: 'client', stage: null, applicable: false, strictest: false },
        { key: 'grant', stage: 'readonly', applicable: true, strictest: true },
      ],
      strictest: ['grant'],
      noMatches: false,
    })
  })

  it('analyzeEffective：应用阶段 / 客户端策略更严时分别由它们决定；并列最严都标出', () => {
    const appOff = analyzeEffective(
      effective({
        appStage: 'off',
        clientStage: 'write_confirm',
        grantStage: 'write',
        effectiveStage: 'off',
      }),
    )
    expect(appOff.strictest).toEqual(['app'])
    expect(appOff.layers.filter((l) => l.strictest).map((l) => l.key)).toEqual(['app'])

    const clientOnly = analyzeEffective(
      effective({
        appStage: 'write',
        clientStage: 'write_confirm',
        grantStage: 'write',
        effectiveStage: 'write_confirm',
      }),
    )
    expect(clientOnly.strictest).toEqual(['client'])
    expect(clientOnly.layers.every((l) => l.applicable)).toBe(true)

    const tie = analyzeEffective(
      effective({
        appStage: 'readonly',
        clientStage: 'readonly',
        grantStage: 'write',
        effectiveStage: 'readonly',
      }),
    )
    expect(tie.strictest).toEqual(['app', 'client'])
    expect(tie.layers.map((l) => l.strictest)).toEqual([true, true, false])
  })

  it('analyzeEffective：不可见授权（hiddenMatches）参与生效时不算"没有命中"', () => {
    const hidden = analyzeEffective(
      effective({
        target: 'ext:github',
        appStage: null,
        appStatus: null,
        clientStage: null,
        grantStage: 'readonly',
        effectiveStage: 'readonly',
        hiddenMatches: 2,
        matches: [],
      }),
    )
    expect(hidden.noMatches).toBe(false)
    expect(hidden.strictest).toEqual(['grant'])
    expect(hidden.layers.find((l) => l.key === 'grant')?.strictest).toBe(true)
  })

  it('analyzeEffective：外部服务只受授权约束；无命中授权时标记 noMatches', () => {
    const ext = analyzeEffective(
      effective({
        target: 'ext:github',
        appStage: null,
        clientStage: null,
        grantStage: 'write',
        effectiveStage: 'write',
        matches: [grant({ app: 'ext:github', maxStage: 'write' })],
      }),
    )
    expect(ext.targetKind).toBe('ext')
    expect(ext.layers).toEqual([
      { key: 'app', stage: null, applicable: false, strictest: false },
      { key: 'client', stage: null, applicable: false, strictest: false },
      { key: 'grant', stage: 'write', applicable: true, strictest: true },
    ])
    expect(ext.strictest).toEqual(['grant'])
    expect(ext.noMatches).toBe(false)

    const none = analyzeEffective(
      effective({
        appStage: 'write',
        clientStage: null,
        grantStage: 'off',
        effectiveStage: 'off',
        matches: [],
      }),
    )
    expect(none.noMatches).toBe(true)
    expect(none.strictest).toEqual(['grant'])
    expect(none.effective).toBe('off')
  })
})

describe('能力调用参数（platform.mcp.grant.*）', () => {
  it('grantsQuery：调用 platform.mcp.grant.list，返回 {items}', async () => {
    const { client, calls } = fake({
      'platform.mcp.grant.list': () => ({ items: [grant()] }),
    })
    const q = grantsQuery(client)
    expect(q.queryKey).toEqual(GRANTS_QUERY_KEY)
    const out = await q.queryFn({})
    expect(out.items).toHaveLength(1)
    expect(calls).toEqual([{ cap: 'platform.mcp.grant.list', args: {}, opts: { signal: undefined } }])
  })

  it('federationQuery：与外部服务页共用缓存键与输出形状', async () => {
    const { client, calls } = fake({
      'platform.federation.list': () => ({ servers: [server('github', 'GitHub')] }),
    })
    const q = federationQuery(client)
    expect(q.queryKey).toEqual(FEDERATION_QUERY_KEY)
    expect(FEDERATION_QUERY_KEY).toEqual(['platform.federation', 'list'])
    const out = await q.queryFn({})
    expect(out.servers).toHaveLength(1)
    expect(calls[0]?.cap).toBe('platform.federation.list')
  })

  it('saveGrant：调用 platform.mcp.grant.set，带幂等键与完整参数；非法草稿不调用后端', async () => {
    const { client, calls } = fake({
      'platform.mcp.grant.set': () => grant({ id: 'g9' }),
    })
    const saved = await saveGrant(
      client,
      {
        subjectType: 'department',
        subjectId: 'd1',
        target: 'crm',
        template: 'confirm',
        includeSubDepartments: true,
        allowEnabled: true,
        allow: ['crm.x.read'],
        deny: [],
      },
      { idempotencyKey: 'k1' },
    )
    expect(saved.id).toBe('g9')
    expect(calls).toEqual([
      {
        cap: 'platform.mcp.grant.set',
        args: {
          subjectType: 'department',
          subjectId: 'd1',
          app: 'crm',
          maxStage: 'write_confirm',
          includeSubDepartments: true,
          toolFilter: { allow: ['crm.x.read'] },
        },
        opts: { idempotencyKey: 'k1' },
      },
    ])
    const bad = fake({})
    await expect(saveGrant(bad.client, { subjectId: '' } as never)).rejects.toThrow()
    expect(bad.calls).toEqual([])
  })

  it('removeGrant：调用 platform.mcp.grant.delete {id}，带幂等键', async () => {
    const { client, calls } = fake({
      'platform.mcp.grant.delete': () => grant({ id: 'g1' }),
    })
    await removeGrant(client, 'g1', { idempotencyKey: 'k2' })
    expect(calls).toEqual([{ cap: 'platform.mcp.grant.delete', args: { id: 'g1' }, opts: { idempotencyKey: 'k2' } }])
  })

  it('previewEffective：调用 platform.mcp.grant.effective，输入 {userId, app, clientId?} 并透传 signal', async () => {
    const { client, calls } = fake({
      'platform.mcp.grant.effective': () => effective(),
    })
    const ac = new AbortController()
    const out = await previewEffective(client, { userId: 'u1', app: 'crm', clientId: 'agent-x' }, { signal: ac.signal })
    expect(out.effectiveStage).toBe('readonly')
    expect(calls).toEqual([
      {
        cap: 'platform.mcp.grant.effective',
        args: { userId: 'u1', app: 'crm', clientId: 'agent-x' },
        opts: { signal: ac.signal },
      },
    ])
    expect(effectiveQueryKey({ userId: 'u1', app: 'crm' })).toEqual([EFFECTIVE_QUERY_KEY, 'u1', 'crm', ''])
    expect(effectiveQueryKey({ userId: 'u1', app: 'crm', clientId: 'c1' })).toEqual([
      EFFECTIVE_QUERY_KEY,
      'u1',
      'crm',
      'c1',
    ])
  })
})
