import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../shared/testing.tsx'
import { SecretsPage } from './app-admin/SecretsPage.tsx'
import { TrashPage } from './app-admin/TrashPage.tsx'
import { ApprovalCenterPage } from './approvals/ApprovalCenterPage.tsx'
import { FederationPage } from './federation/FederationPage.tsx'
import { NotificationList } from './notifications/NotificationList.tsx'
import { CompaniesPage } from './platform-admin/CompaniesPage.tsx'
import { DepartmentsPage } from './platform-admin/DepartmentsPage.tsx'
import { GroupMembersView, GroupsPage } from './platform-admin/GroupsPage.tsx'
import { LoginMethodsSection } from './platform-admin/IdpPage.tsx'
import { PlatformRolesPage, RoleGrantForm } from './platform-admin/PlatformRolesPage.tsx'

// 第 12.10.4 节：每个列表、待办都必须有空状态（插图 + 一句话说明 + 主操作），不允许只显示 "暂无数据"。

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

async function render(
  node: ReactNode,
  seed: Array<[readonly unknown[], unknown]>,
  path = '/',
  route = '*',
  lng = 'zh-CN',
): Promise<string> {
  const qc = new QueryClient()
  for (const [k, v] of seed) qc.setQueryData(k, v)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <Routes>
          <Route path={route} element={node} />
        </Routes>
      </RendererProvider>
    </QueryClientProvider>,
    lng,
    path,
  )
}

const empty = (html: string) => {
  expect(html).toContain('data-zk="empty"')
  expect(html).not.toContain('暂无数据')
}

describe('空状态（EmptyState）', () => {
  it('部门：说明 + "新建部门" 文字链（页头已有主按钮）', async () => {
    const html = await render(<DepartmentsPage />, [[['platform.org.tree', false], { departments: [] }]])
    empty(html)
    expect(html).toContain('还没有部门')
    expect(html).toContain('data-action="empty-create-department"')
  })

  it('公司：没有部门时说明公司由部门标记而来，并引导去新建部门', async () => {
    const html = await render(<CompaniesPage />, [
      [['platform.org.tree', false], { departments: [] }],
      [['platform.company.list'], { items: [] }],
    ])
    empty(html)
    expect(html).toContain('把它标记为公司')
    expect(html).toContain('href="/admin/departments"')
  })

  it('添加平台角色成员：标题写明角色；分级管理员只能选用户、按角色显示提示，没有部门时引导去建部门', async () => {
    const noop = () => {}
    const base = { subject: { subjectType: 'user' as const }, onSubject: noop, onScope: noop }
    const html = await render(
      <RoleGrantForm {...base} roleKey="org_admin" roleTitle="分级管理员" scope={undefined} />,
      [[['platform.org.tree', false], { departments: [] }]],
    )
    expect(html).toContain('分级管理员')
    expect(html).not.toContain('只能选择你管理范围内更下级的部门')
    expect(html).toContain('请先新建部门')
    expect(html).toContain('href="/admin/departments"')
    expect(html).not.toContain('aria-label="类型"')
    expect(html).toContain('搜索姓名或用户名')
    // 分级管理员向下授权时显示范围限制
    const sub = await render(
      <RoleGrantForm
        {...base}
        roleKey="org_admin"
        roleTitle="分级管理员"
        scope={{ depts: new Set(['d1']), roots: new Set(['d1']) }}
      />,
      [[['platform.org.tree', false], { departments: [{ id: 'd1', name: '华东', status: 'active' }] }]],
    )
    expect(sub).toContain('只能选择你管理范围内更下级的部门')
    expect(sub).not.toContain('请先新建部门')
    // 其他角色可选用户或用户组
    const other = await render(<RoleGrantForm {...base} roleKey="auditor" roleTitle="审计员" scope={undefined} />, [])
    expect(other).toContain('aria-label="类型"')
  })

  it('平台角色：每个角色说明职责', async () => {
    const roles = ['platform_admin', 'auditor', 'app_creator', 'org_admin'].map((role) => ({
      role,
      title: role,
      members: [],
    }))
    const html = await render(<PlatformRolesPage />, [[['platform.role.list'], { roles }]])
    expect(html).toContain('管理整个平台')
    expect(html).toContain('只读查看审计')
    expect(html).toContain('创建新应用')
    expect(html).toContain('只能管理指定部门')
  })

  it('用户组：列表与成员都有空状态', async () => {
    const html = await render(<GroupsPage />, [[['platform.group', 'list', ''], { items: [] }]])
    empty(html)
    expect(html).toContain('还没有用户组')
    expect(html).toContain('data-action="empty-create-group"')
    const members = await renderHtml(<GroupMembersView members={[]} onRemove={() => {}} />)
    empty(members)
    expect(members).toContain('这个用户组还没有成员')
  })

  it('单点登录与 LDAP（原身份源，ADR-421）：空表格只留说明，不再重复右上角的新建按钮', async () => {
    const html = await render(<LoginMethodsSection />, [[['platform.idp.list'], { items: [] }]])
    empty(html)
    expect(html).toContain('还没有单点登录或 LDAP')
    expect(html).not.toContain('data-action="empty-create-idp"')
    // 右上角的新建按钮保留
    expect(html).toContain('data-action="login-method-create"')
  })

  it('外部服务', async () => {
    const html = await render(<FederationPage />, [[['platform.federation', 'list'], { servers: [] }]])
    empty(html)
    expect(html).toContain('还没有登记外部服务')
    expect(html).toContain('data-action="empty-register-federation"')
  })

  it('密钥：空状态不再重复卡片头的主按钮（一屏只有一个主色实心按钮）', async () => {
    const html = await render(
      <SecretsPage />,
      [[['crm', 'secret.list'], { items: [] }]],
      '/apps/crm/admin/secrets',
      '/apps/:app/admin/secrets',
    )
    empty(html)
    expect(html).toContain('还没有密钥')
    expect(html).not.toContain('data-action="empty-set-secret"')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
  })

  it('回收站', async () => {
    const html = await render(
      <TrashPage />,
      [[['crm', 'trash.list', 'trashed'], { items: [] }]],
      '/apps/crm/admin/trash',
      '/apps/:app/admin/trash',
    )
    empty(html)
    expect(html).toContain('回收站是空的')
  })

  it('通知：空列表与只看未读', async () => {
    const all = await renderHtml(<NotificationList items={[]} onMarkRead={() => {}} />)
    empty(all)
    expect(all).toContain('暂时没有通知')
    const unread = await renderHtml(<NotificationList items={[]} unreadOnly onMarkRead={() => {}} />)
    expect(unread).toContain('没有未读通知')
  })

  it('应用内待办：按页签给出说明', async () => {
    const html = await render(
      <ApprovalCenterPage />,
      [[['approval.list', 'crm', 'tasks'], { items: [] }]],
      '/a/crm/approvals',
      '/a/:app/approvals',
    )
    empty(html)
    expect(html).toContain('没有需要你处理的审批')
  })
})

describe('待办页命名（第 12.3.5、12.12.2 节："我的待办"）', () => {
  it('页面标题为 "我的待办"，第一个页签为 "待我审批"，不再出现 "审批中心"', async () => {
    const html = await render(
      <ApprovalCenterPage />,
      [[['approval.list', 'crm', 'tasks'], { items: [] }]],
      '/a/crm/approvals',
      '/a/:app/approvals',
    )
    expect(html).toContain('我的待办')
    expect(html).toContain('待我审批')
    expect(html).not.toContain('审批中心')
  })

  it('?tab=initiated 打开 "我发起的" 页签', async () => {
    const html = await render(
      <ApprovalCenterPage />,
      [[['approval.list', 'crm', 'initiated'], { items: [] }]],
      '/a/crm/approvals?tab=initiated',
      '/a/:app/approvals',
    )
    expect(html).toContain('你还没有发起过审批')
  })
})
