import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError, createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { permsForRoles } from '../../test-fixtures/permissions.fixtures.ts'
import { SkillGrantsView, SkillsAdminPage } from './SkillsAdminPage.tsx'
import { SKILL_LIST_KEY, type SkillGrant, type SkillItem } from './skillsAdmin.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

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

const ORG = {
  departments: [
    {
      id: 'd1',
      name: '华东',
      parentId: null,
      status: 'active',
      members: [],
      children: [{ id: 'd2', name: '上海', parentId: 'd1', status: 'active', members: [], children: [] }],
    },
  ],
}

function seedOrg(qc: QueryClient) {
  qc.setQueryData(['platform.org.tree', false], ORG)
  qc.setQueryData(['platform.org.tree', 'members'], ORG)
}

async function renderPage(
  opts: {
    roles?: string[]
    adminScope?: Array<{ id: string; name: string }>
    items?: SkillItem[]
    error?: unknown
    lng?: string
  } = {},
) {
  const roles = opts.roles ?? ['platform_admin']
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  seedOrg(qc)
  qc.setQueryData(['platform.user.me'], {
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
    platformRoles: roles,
    ...(opts.adminScope ? { adminScope: opts.adminScope } : {}),
  })
  qc.setQueryData(PERMISSIONS_QUERY_KEY, permsForRoles(roles, { orgScope: opts.adminScope ?? [] }))
  if (opts.error === undefined) qc.setQueryData(SKILL_LIST_KEY, { items: opts.items ?? [] })
  else
    await qc.prefetchQuery({
      queryKey: SKILL_LIST_KEY,
      queryFn: async () => {
        throw opts.error
      },
      retry: false,
    })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <SkillsAdminPage />
      </RendererProvider>
    </QueryClientProvider>,
    opts.lng ?? 'zh-CN',
  )
}

const buttonTag = (html: string, action: string) =>
  new RegExp(`<button[^>]*data-action="${action}"[^>]*>`).exec(html)?.[0] ?? ''

describe('/admin/skills：Skill 列表', () => {
  it('平台管理员：列表展示名称/版本/状态/范围与操作（分发、编辑外露；启停/删除进更多菜单）', async () => {
    const html = await renderPage({
      items: [
        item(),
        item({
          id: 's2',
          name: 'dept-skill',
          title: '部门技能',
          version: 2,
          scopeLevel: 'department',
          ownerDeptId: 'd1',
          enabled: false,
        }),
        item({ id: 's3', name: 'builtin-helper', title: '内置助手', scopeLevel: 'builtin' }),
      ],
    })
    expect(html).toContain('技能分发')
    expect(html).toContain('合同审核')
    expect(html).toContain('contract-review')
    expect(html).toContain('v1')
    expect(html).toContain('部门技能')
    expect(html).toContain('v2')
    expect(html).toContain('组织')
    expect(html).toContain('部门 · 华东')
    expect(html).toContain('内置')
    expect(html).toContain('启用')
    expect(html).toContain('停用')
    // 分发、编辑外露；危险删除不在行内外露
    expect((html.match(/data-action="skill-grants"/g) ?? []).length).toBe(3)
    expect((html.match(/data-action="skill-edit"/g) ?? []).length).toBe(3)
    expect((html.match(/data-action="row-more"/g) ?? []).length).toBe(3)
    expect(html).not.toContain('data-action="skill-delete"')
    // 页头唯一主按钮
    expect(html).toContain('data-action="create-skill"')
    expect(buttonTag(html, 'create-skill')).toContain('ant-btn-primary')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
  })

  it('分级管理员：只能管理所辖部门内的部门级技能；其他可见 Skill 只读并给出范围提示', async () => {
    const html = await renderPage({
      roles: ['org_admin'],
      adminScope: [{ id: 'd1', name: '华东' }],
      items: [
        item({ id: 's1', name: 'dept-skill', title: '部门技能', scopeLevel: 'department', ownerDeptId: 'd1' }),
        item({ id: 's2', name: 'org-skill', title: '组织技能', scopeLevel: 'org' }),
        item({ id: 's3', name: 'builtin-helper', title: '内置助手', scopeLevel: 'builtin' }),
      ],
    })
    expect(html).toContain('你当前是分级管理员')
    expect(html).toContain('只能创建 / 管理所辖部门范围内的部门级技能')
    // 只有第一个（范围内部门级）有操作；其余只读
    expect((html.match(/data-action="skill-edit"/g) ?? []).length).toBe(1)
    expect((html.match(/data-action="row-more"/g) ?? []).length).toBe(1)
    expect((html.match(/只读/g) ?? []).length).toBeGreaterThanOrEqual(2)
    expect(html).toContain('部门 · 华东')
  })

  it('空状态：说明 Skill 的用途并给出新建的文字链入口（不是第二个主按钮）', async () => {
    const html = await renderPage({ items: [] })
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('还没有技能')
    expect(html).toContain('data-action="empty-create-skill"')
    expect(buttonTag(html, 'empty-create-skill')).not.toContain('ant-btn-primary')
    expect(html).toContain('data-action="create-skill"')
  })

  it('非管理员直接访问：只读展示（无新建按钮、无行操作）并说明权限', async () => {
    const html = await renderPage({
      roles: [],
      items: [item({ scopeLevel: 'department', ownerDeptId: 'd1' })],
    })
    expect(html).toContain('data-zk="skills-no-permission"')
    expect(html).toContain('只有平台管理员或分级管理员可以创建、编辑和分发技能')
    expect(html).not.toContain('data-action="create-skill"')
    expect(html).not.toContain('data-action="skill-edit"')
    expect(html).toContain('只读')
  })

  it('读取失败：ErrorState 与重试，不显示空态', async () => {
    const html = await renderPage({
      error: new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true }),
    })
    expect(html).toContain('data-state="error"')
    expect(html).toContain('data-action="retry"')
    expect(html).not.toContain('还没有技能')
  })

  it('加载中：显示骨架屏', async () => {
    const qc = new QueryClient()
    seedOrg(qc)
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <SkillsAdminPage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('ant-skeleton')
    expect(html).toContain('技能分发')
  })

  it('英文文案：标题、新建与只读标签', async () => {
    const html = await renderPage({ items: [item()], lng: 'en-US' })
    expect(html).toContain('Skill distribution')
    expect(html).toContain('New skill')
    expect(html).toContain('v1')
    expect(html).not.toContain('技能分发')
  })
})

describe('分发列表（SkillGrantsView）', () => {
  const grants: SkillGrant[] = [
    { subjectType: 'user', subjectId: 'u1', includeSubDepartments: false },
    { subjectType: 'group', subjectId: 'g1', includeSubDepartments: false },
    { subjectType: 'department', subjectId: 'd1', includeSubDepartments: true },
  ]
  const names: Record<string, string> = { u1: '张三', g1: '销售组', d1: '法务部' }

  it('展示当前 grants：类型标签 + 显示名 + 含下级部门标记 + 撤回菜单', async () => {
    const html = await renderHtml(
      <SkillGrantsView
        grants={grants}
        subjectName={(g) => names[g.subjectId] ?? g.subjectId}
        orgAdmin={false}
        busy={false}
        onRevoke={() => {}}
      />,
    )
    expect(html).toContain('张三')
    expect(html).toContain('销售组')
    expect(html).toContain('法务部')
    expect(html).toContain('含下级部门')
    expect(html).toContain('用户')
    expect(html).toContain('用户组')
    expect(html).toContain('部门')
    expect((html.match(/data-action="row-more"/g) ?? []).length).toBe(3)
    expect(html).not.toContain('data-action="skill-revoke"')
    // 不把内部 ID 当主体名称展示
    expect(html).not.toContain('>u1<')
  })

  it('空分发：说明如何分发；分级管理员显示范围提示', async () => {
    const html = await renderHtml(
      <SkillGrantsView grants={[]} subjectName={() => ''} orgAdmin busy={false} onRevoke={() => {}} />,
    )
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('还没有分发')
    expect(html).toContain('分级管理员只能分发给管理范围内的员工、用户组或部门')
  })
})
