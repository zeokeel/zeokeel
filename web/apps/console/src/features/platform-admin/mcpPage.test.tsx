import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError, createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { permsForRoles } from '../../test-fixtures/permissions.fixtures.ts'
import { EffectiveResultView, McpGrantsTable, McpPage } from './McpPage.tsx'
import type { McpGrantEffectiveOutput, McpGrantItem } from './mcpGrant.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const me = (platformRoles: string[]) => ({
  id: 'me-1',
  username: 'admin',
  displayName: '管理员',
  email: null,
  phone: null,
  status: 'active',
  locale: 'zh-CN',
  timezone: 'Asia/Shanghai',
  managerId: null,
  isService: false,
  departments: [],
  createdAt: '',
  updatedAt: '',
  lastLoginAt: null,
  platformRoles,
})

const grant = (over: Partial<McpGrantItem> = {}): McpGrantItem => ({
  id: 'g-1',
  subjectType: 'user',
  subjectId: 'user-secret-id',
  subjectName: '张三',
  includeSubDepartments: false,
  app: 'crm',
  maxStage: 'readonly',
  toolFilter: null,
  createdBy: 'me-1',
  createdAt: '2026-12-14T08:00:00Z',
  ...over,
})

const apps = [
  { key: 'crm', name: '客户管理', status: 'active' },
  { key: 'oa', name: '办公', status: 'active' },
]
const servers = [
  { id: 's1', prefix: 'github', kind: 'mcp', title: 'GitHub', url: 'https://mcp.example.com', status: 'active' },
]

const effective = (over: Partial<McpGrantEffectiveOutput> = {}): McpGrantEffectiveOutput => ({
  userId: 'user-secret-id',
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

async function renderPage(
  opts: {
    roles?: string[]
    grants?: McpGrantItem[]
    apps?: typeof apps
    servers?: typeof servers
    lng?: string
    errors?: Array<[readonly unknown[], unknown]>
  } = {},
) {
  const roles = opts.roles ?? ['platform_admin']
  // 测试用 SSR 渲染：不让错误查询在挂载时被乐观地重新拉取（否则 SSR 只能看到 pending 骨架）
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  const errKeys = new Set((opts.errors ?? []).map(([k]) => JSON.stringify(k)))
  const failed = (k: readonly unknown[]) => errKeys.has(JSON.stringify(k))
  qc.setQueryData(['platform.user.me'], me(roles))
  qc.setQueryData(PERMISSIONS_QUERY_KEY, permsForRoles(roles))
  if (!failed(['platform.mcp.grant.list'])) qc.setQueryData(['platform.mcp.grant.list'], { items: opts.grants ?? [] })
  if (roles.includes('platform_admin')) {
    if (!failed(['platform.app.list'])) qc.setQueryData(['platform.app.list'], opts.apps ?? apps)
    if (!failed(['platform.federation', 'list']))
      qc.setQueryData(['platform.federation', 'list'], { servers: opts.servers ?? servers })
  }
  // 先让失败的查询真正进入 error 状态（retry: false，不等待重试）
  for (const [k, e] of opts.errors ?? [])
    await qc.prefetchQuery({
      queryKey: k,
      queryFn: async () => {
        throw e
      },
      retry: false,
    })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <McpPage />
      </RendererProvider>
    </QueryClientProvider>,
    opts.lng ?? 'zh-CN',
  )
}

const forbidden = () => new ApiError(403, { code: 'forbidden', message: '无权限', retryable: false })

describe('/admin/mcp：已授权列表（platform.mcp.grant.list）', () => {
  it('平台管理员：主体、目标、业务阶段与工具限制摘要；不暴露内部 ID 与原始 JSON', async () => {
    const html = await renderPage({
      grants: [
        grant({
          id: 'grant-secret-1',
          subjectType: 'user',
          subjectId: 'user-secret-id-1',
          subjectName: '张三',
          app: 'crm',
          maxStage: 'readonly',
        }),
        grant({
          id: 'grant-secret-2',
          subjectType: 'department',
          subjectId: 'dept-secret-id',
          subjectName: '销售部',
          includeSubDepartments: true,
          app: null,
          maxStage: 'write_confirm',
          toolFilter: { deny: ['crm.opportunity.delete'] },
        }),
        grant({
          id: 'grant-secret-3',
          subjectType: 'group',
          subjectId: 'group-secret-id',
          subjectName: '销售一组',
          app: 'ext:github',
          maxStage: 'write',
          toolFilter: { allow: ['gh.issue.list', 'gh.issue.create'], deny: ['gh.issue.delete'] },
        }),
        grant({
          id: 'grant-secret-4',
          subjectType: 'user',
          subjectId: 'user-secret-id-2',
          subjectName: '李四',
          app: 'ext:ghost',
          maxStage: 'off',
        }),
      ],
    })
    expect(html).toContain('在其他 AI 工具中使用')
    expect(html).toContain('已设置的限制')
    expect(html).toContain('共 4 条')
    expect(html).toContain('限制对象')
    expect(html).toContain('最高阶段')
    expect(html).toContain('工具限制')
    // 主体用业务名称 + 类型标签，不显示内部 ID
    expect(html).toContain('张三')
    expect(html).toContain('销售部')
    expect(html).toContain('销售一组')
    expect(html).toContain('李四')
    expect(html).toContain('含下级部门')
    // 目标：应用名 / 全部应用 / 外部服务名（清单里没有的外部服务给业务化回退）
    expect(html).toContain('客户管理')
    expect(html).toContain('全部应用')
    expect(html).toContain('GitHub')
    expect(html).toContain('外部服务（ghost）')
    // 阶段用业务语言，不用 off/readonly 等原始值
    expect(html).toContain('只读')
    expect(html).toContain('写需确认')
    expect(html).toContain('可写入')
    expect(html).toContain('禁止')
    expect(html).not.toContain('>readonly<')
    expect(html).not.toContain('>off<')
    // 工具限制摘要
    expect(html).toContain('不限')
    expect(html).toContain('禁止 1 个工具')
    expect(html).toContain('仅允许 2 个工具，禁止 1 个工具')
    // 不暴露原始 grant / tool_filter / JSON / ID
    for (const raw of [
      'subjectId',
      'subjectName',
      'maxStage',
      'toolFilter',
      'createdBy',
      'user-secret-id',
      'dept-secret-id',
      'group-secret-id',
    ]) {
      expect(html, raw).not.toContain(raw)
    }
    expect(html).not.toContain('{"allow"')
    expect(html).not.toContain('ext:github')
    expect(html).not.toContain('ext:ghost')
    // 行操作：编辑外露，删除收进"更多"菜单（危险操作不外露在行内）
    expect(html).toContain('data-action="grant-edit"')
    expect(html).toContain('data-action="row-more"')
    expect(html).not.toContain('data-action="grant-delete"')
  })

  it('空状态：说明未授权的后果并给出添加授权的文字链入口（不是第二个主按钮）', async () => {
    const html = await renderPage({ grants: [] })
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('还没有 MCP 限制')
    expect(html).toContain('添加第一条限制')
    expect(html).toContain('data-action="empty-add-grant"')
    const emptyBtn = /<button[^>]*data-action="empty-add-grant"[^>]*>/.exec(html)?.[0] ?? ''
    expect(emptyBtn).not.toContain('ant-btn-primary')
    // 页头只有一个主按钮："添加授权"
    expect(html).toContain('data-action="add-grant"')
    // 预览区显示初始引导（不是空白）
    expect(html).toContain('选择一位用户和目标，查看实际能做什么')
  })

  it('分级管理员：提示只能管理外部服务授权，页面只呈现外部服务授权与预览', async () => {
    const html = await renderPage({
      roles: ['org_admin'],
      grants: [
        grant({
          id: 'grant-secret-9',
          app: 'ext:github',
          subjectName: '销售部',
          subjectType: 'department',
          subjectId: 'dept-secret-id',
        }),
      ],
    })
    expect(html).toContain('你当前是分级管理员')
    expect(html).toContain('这里只显示你管理范围内的外部服务访问限制')
    expect(html).toContain('应用与「全部应用」的限制由平台管理员管理')
    expect(html).toContain('外部服务清单由平台管理员维护')
    // 外部服务清单不可用：从已有授权推出前缀并显示业务化名称
    expect(html).toContain('外部服务（github）')
    // 不出现平台管理员才有的应用目标提示与告警
    expect(html).not.toContain('应用列表读取失败')
    expect(html).not.toContain('客户管理')
    expect(html).not.toContain('data-zk="mcp-org-hint" hidden')
  })

  it('分级管理员空状态：引导添加外部服务授权', async () => {
    const html = await renderPage({ roles: ['org_admin'], grants: [] })
    expect(html).toContain('还没有外部服务限制')
    expect(html).toContain('添加外部服务限制')
    expect(html).toContain('data-action="empty-add-grant"')
  })

  it('列表加载失败：显示 ErrorState 与重试，而不是空状态', async () => {
    const html = await renderPage({
      grants: [],
      errors: [
        [['platform.mcp.grant.list'], new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true })],
      ],
    })
    expect(html).toContain('data-state="error"')
    expect(html).not.toContain('还没有 MCP 限制')
    expect(html).toContain('data-action="retry"')
  })

  it('应用 / 外部服务清单读取失败时优雅降级并提示（仍可用手填前缀授权外部服务）', async () => {
    const html = await renderPage({
      grants: [],
      errors: [
        [['platform.app.list'], new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true })],
        [['platform.federation', 'list'], forbidden()],
      ],
    })
    expect(html).toContain('应用列表读取失败')
    expect(html).toContain('外部服务清单读取失败')
    expect(html).toContain('可手动填写外部服务前缀')
  })
})

describe('McpGrantsTable 组件（按角色与列表渲染）', () => {
  it('按主体类型显示中文标签，并保留"全部应用"与未知名回退', async () => {
    const html = await renderHtml(
      <McpGrantsTable
        grants={[
          grant({ id: 'a', subjectType: 'group', subjectName: '运营组', app: 'oa' }),
          grant({ id: 'b', subjectType: 'department', subjectName: '研发部', includeSubDepartments: true, app: null }),
          grant({ id: 'c', subjectName: '王五', app: 'ext:unknown' }),
        ]}
        apps={apps}
        servers={servers}
        busy={false}
        onEdit={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(html).toContain('用户组')
    expect(html).toContain('运营组')
    expect(html).toContain('部门')
    expect(html).toContain('研发部')
    expect(html).toContain('含下级部门')
    expect(html).toContain('全部应用')
    expect(html).toContain('外部服务（unknown）')
  })

  it('空列表不渲染表格行（空状态由页面负责）', async () => {
    const html = await renderHtml(
      <McpGrantsTable grants={[]} apps={apps} servers={servers} busy={false} onEdit={() => {}} onDelete={() => {}} />,
    )
    expect(html).not.toContain('data-action="grant-edit"')
  })
})

describe('有效权限预览结果卡（EffectiveResultView）', () => {
  it('展示最终阶段、三层来源、最严层、命中授权与合并后的工具限制', async () => {
    const html = await renderHtml(
      <EffectiveResultView result={effective()} userName="张三" apps={apps} servers={servers} />,
    )
    expect(html).toContain('data-zk="effective-result"')
    expect(html).toContain('张三')
    expect(html).toContain('客户管理')
    expect(html).toContain('最终生效阶段')
    expect(html).toContain('只读')
    // 三层来源与最严层标记：应用阶段为可写入但授权上限只读，由授权上限决定
    expect(html).toContain('应用阶段')
    expect(html).toContain('AI 客户端策略')
    expect(html).toContain('限制上限')
    expect(html).toContain('最严')
    expect(html).toContain('各层取最严：由「限制上限」决定最终结果。')
    // 未给 clientId：客户端层不参与（结果为上限）
    expect(html).toContain('未指定客户端，未计入客户端策略（结果为上限）')
    // 应用状态正常时不显示告警
    expect(html).not.toContain('data-zk="app-status-warn"')
    // 命中的授权来源（为什么）
    expect(html).toContain('命中的限制来源')
    expect(html).toContain('限制范围：客户管理')
    expect(html).toContain('上限：只读')
    // 合并后的工具限制摘要
    expect(html).toContain('合并后的工具限制')
    expect(html).toContain('不限')
    // 不显示原始 userId 与 JSON
    expect(html).not.toContain('user-secret-id')
    expect(html).not.toContain('subjectId')
    expect(html).not.toContain('{"')
  })

  it('三层并列最严时都标出最严；外部服务只受授权约束；应用阶段可不参与', async () => {
    const tie = await renderHtml(
      <EffectiveResultView
        result={effective({
          appStage: 'readonly',
          clientStage: 'readonly',
          grantStage: 'write',
          effectiveStage: 'readonly',
        })}
        userName="张三"
        apps={apps}
      />,
    )
    expect(tie).toContain('各层取最严：由「应用阶段」、「AI 客户端策略」决定最终结果。')
    expect((tie.match(/data-zk="strictest-tag"/g) ?? []).length).toBe(2)

    const ext = await renderHtml(
      <EffectiveResultView
        result={effective({
          userId: 'u-1',
          target: 'ext:github',
          appStage: null,
          appStatus: null,
          clientStage: null,
          clientPolicyApplied: false,
          grantStage: 'write',
          effectiveStage: 'write',
          allow: [],
          deny: ['gh.issue.delete'],
          hiddenMatches: 0,
          matches: [grant({ app: 'ext:github', maxStage: 'write', toolFilter: { allow: [] } })],
        })}
        userName="张三"
        servers={servers}
      />,
    )
    expect(ext).toContain('GitHub')
    expect(ext).toContain('可写入')
    expect(ext).toContain('不适用（外部服务只受限制约束）')
    expect(ext).toContain('外部服务只受限制约束：最终阶段由命中的限制上限决定。')
    expect(ext).toContain('不允许任何工具')
    expect(ext).toContain('白名单为空：所有工具都会被拒绝。')
    expect(ext).toContain('工具限制：不允许任何工具')
  })

  it('没有命中授权：解释为什么最终是禁止，并给出排查方向', async () => {
    const html = await renderHtml(
      <EffectiveResultView
        result={effective({
          appStage: 'write',
          clientStage: null,
          grantStage: 'off',
          effectiveStage: 'off',
          allow: null,
          deny: [],
          matches: [],
        })}
        userName="张三"
        apps={apps}
      />,
    )
    expect(html).toContain('禁止')
    expect(html).toContain('没有命中任何限制：按应用自己的开放程度生效。')
    expect(html).toContain('没有命中任何限制：')
    expect(html).toContain('“全部应用”不自动覆盖之后新建的应用')
    expect(html).toContain('限制上限')
  })

  it('多条命中授权：列出全部来源与各自的上限 / 工具限制（含全部应用范围说明）', async () => {
    const html = await renderHtml(
      <EffectiveResultView
        result={effective({
          appStage: 'write',
          clientStage: null,
          grantStage: 'readonly',
          effectiveStage: 'readonly',
          matches: [
            grant({ id: 'm1', subjectName: '张三', maxStage: 'readonly', app: null }),
            grant({
              id: 'm2',
              subjectType: 'group',
              subjectName: '销售组',
              maxStage: 'write',
              toolFilter: { allow: ['crm.lead.list'] },
            }),
          ],
        })}
        userName="张三"
        apps={apps}
      />,
    )
    expect(html).toContain('限制范围：全部应用（仅覆盖该限制创建前创建的应用）')
    expect(html).toContain('限制范围：客户管理')
    expect(html).toContain('上限：只读')
    expect(html).toContain('上限：可写入')
    expect(html).toContain('销售组')
    expect(html).toContain('工具限制：仅允许 1 个工具')
  })

  it('指定客户端且计入策略（clientPolicyApplied=true）：客户端层参与并可成为最严层', async () => {
    const html = await renderHtml(
      <EffectiveResultView
        result={effective({
          appStage: 'write',
          clientStage: 'write_confirm',
          clientPolicyApplied: true,
          grantStage: 'write',
          effectiveStage: 'write_confirm',
          matches: [grant({ maxStage: 'write' })],
        })}
        userName="张三"
        apps={apps}
      />,
    )
    expect(html).toContain('客户端访问策略中的最高阶段')
    expect(html).toContain('写需确认')
    expect(html).toContain('各层取最严：由「AI 客户端策略」决定最终结果。')
    expect(html).not.toContain('未指定客户端')
  })

  it('应用状态异常（appStatus 非 active）：提示预览只合并阶段、实际调用可能失败', async () => {
    const html = await renderHtml(
      <EffectiveResultView
        result={effective({
          appStatus: 'disabled',
          appStage: 'write',
          grantStage: 'readonly',
          effectiveStage: 'readonly',
        })}
        userName="张三"
        apps={apps}
      />,
    )
    expect(html).toContain('data-zk="app-status-warn"')
    expect(html).toContain('应用当前状态为「已停用」')
    expect(html).toContain('预览只展示阶段合并，实际调用可能因应用不可用而失败')
  })

  it('存在不可见授权（hiddenMatches>0）：只提示数量，不展示明细；不算"没有命中授权"', async () => {
    const html = await renderHtml(
      <EffectiveResultView
        result={effective({
          target: 'ext:github',
          appStage: null,
          appStatus: null,
          clientStage: null,
          clientPolicyApplied: false,
          grantStage: 'readonly',
          effectiveStage: 'readonly',
          allow: null,
          deny: [],
          hiddenMatches: 2,
          matches: [],
        })}
        userName="张三"
        servers={servers}
      />,
    )
    expect(html).toContain('data-zk="hidden-matches"')
    expect(html).toContain('另有 2 条不可见限制参与生效（平台级/范围外）')
    expect(html).toContain('当前没有可见的限制来源')
    expect(html).toContain('共 2 条')
    expect(html).not.toContain('没有命中任何限制')
    expect(html).not.toContain('data-zk="effective-match"')
  })

  it('英文文案：阶段、最严层、命中来源与工具限制摘要', async () => {
    const html = await renderHtml(
      <EffectiveResultView result={effective()} userName="Zhang San" apps={apps} servers={servers} />,
      'en-US',
    )
    expect(html).toContain('Read only')
    expect(html).toContain('App stage')
    expect(html).toContain('Strictest')
    expect(html).toContain('Matched limits')
    expect(html).toContain('Unlimited')
    expect(html).not.toContain('只读')
  })
})

describe('页面上的预览入口（不调用后端也能渲染初始态）', () => {
  it('页首预览卡显示用户 / 目标 / 预览按钮与高级折叠', async () => {
    const html = await renderPage({ grants: [grant()] })
    expect(html).toContain('有效权限预览')
    expect(html).toContain('data-action="preview-effective"')
    expect(html).toContain('预览生效权限')
    expect(html).toContain('高级：按指定 AI 客户端预览（可选）')
    expect(html).toContain('选择一位用户和目标，查看实际能做什么')
  })
})
