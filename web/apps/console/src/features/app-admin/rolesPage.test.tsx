import type { AppRoleExplainOutput, AppRoleItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { RoleExplainView, RoleGroupsView, RoleImpactNotice } from './RolesPage.tsx'

const roles: AppRoleItem[] = [
  {
    id: 'rol_admin',
    name: 'admin',
    title: '应用负责人',
    builtin: true,
    memberCount: 1,
    level: 'owner',
    summary: '可修改应用结构、管理全部成员、查看和修改全部数据',
  },
  { id: 'rol_biz_admin', name: 'biz_admin', title: '业务管理员', builtin: true, memberCount: 0, level: 'biz_admin' },
  {
    id: 'r1',
    name: 'staff',
    title: '员工',
    builtin: false,
    memberCount: 3,
    level: 'business',
    default: true,
    summary: '可查看、新建本人负责的资产',
  },
]

describe('角色分组（第 12.11.5 节）', () => {
  it('内置角色与业务角色两组，带等级标记与一句说明', async () => {
    const html = await renderHtml(<RoleGroupsView roles={roles} selected={undefined} onSelect={() => {}} />)
    expect(html).toContain('内置角色')
    expect(html).toContain('业务角色')
    expect(html).toContain('最高权限')
    expect(html).toContain('管成员 · 看全部数据')
    expect(html).toContain('可修改应用结构、管理全部成员、查看和修改全部数据')
    expect(html).toContain('可查看、新建本人负责的资产')
    expect(html.indexOf('应用负责人')).toBeLessThan(html.indexOf('员工'))
  })
})

describe('高权限授予警示（ADR-230）', () => {
  it('显示服务端说明、影响人数、警告与 "我了解" 勾选', async () => {
    const html = await renderHtml(
      <RoleImpactNotice
        impact={{
          roleId: 'rol_admin',
          level: 'owner',
          high: true,
          summary: '授予 销售部（含下级部门，约 37 人）「应用负责人」：他们将能修改应用结构',
          affectedUsers: 37,
          warnings: ['按部门授予负责人：将来调入该部门的人也会自动成为负责人'],
        }}
        showCount
        acknowledged={false}
        onAcknowledge={() => {}}
      />,
    )
    expect(html).toContain('data-zk="role-impact"')
    expect(html).toContain('ant-alert-error')
    expect(html).toContain('他们将能修改应用结构')
    expect(html).toContain('将影响约 37 人')
    expect(html).toContain('将来调入该部门的人也会自动成为负责人')
    expect(html).toContain('我了解这会授予高权限')
  })
})

describe('按人查看（ADR-239）', () => {
  it('列出有效角色与来源', async () => {
    const out: AppRoleExplainOutput = {
      user: { id: 'u1', displayName: '张三' },
      canUse: true,
      roles: [
        {
          id: 'r1',
          name: 'staff',
          title: '员工',
          level: 'business',
          sources: [
            { type: 'group', name: '销售组' },
            { type: 'department', name: '华东销售部', includeSubDepartments: true },
          ],
        },
      ],
    }
    const html = await renderHtml(<RoleExplainView data={out} onAdd={() => {}} canAdd />)
    expect(html).toContain('员工')
    expect(html).toContain('经用户组「销售组」')
    expect(html).toContain('经部门「华东销售部」（含下级）')
  })
  it('没有角色时说明原因并可添加到角色', async () => {
    const out: AppRoleExplainOutput = { user: { id: 'u2', displayName: '李四' }, canUse: false, roles: [] }
    const html = await renderHtml(<RoleExplainView data={out} onAdd={() => {}} canAdd />)
    expect(html).toContain('他不在本应用的任何角色中，因此看不到这个应用')
    expect(html).toContain('添加到角色')
  })
})
