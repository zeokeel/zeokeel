import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AppCompanyView, AppSettingsView } from './AppSettingsPage.tsx'
import { DriftView } from './DriftPage.tsx'
import { RoleMembersView } from './RolesPage.tsx'

describe('应用管理视图', () => {
  it('角色成员：类型、显示名、含下级部门', async () => {
    const html = await renderHtml(
      <RoleMembersView
        members={[
          {
            subjectType: 'department',
            subjectId: 'd1',
            displayName: '销售部',
            includeSubDepartments: true,
            createdAt: 't',
          },
          {
            subjectType: 'user',
            subjectId: '0193a1b2-xxxx',
            displayName: '',
            includeSubDepartments: false,
            createdAt: 't',
          },
        ]}
        onUnbind={() => {}}
      />,
    )
    expect(html).toContain('销售部')
    expect(html).toContain('含下级部门')
    expect(html).toContain('0193a1b2')
  })

  it('按部门授予的成员：显示负责的部门（含下级），同一人不同部门分行', async () => {
    const html = await renderHtml(
      <RoleMembersView
        members={[
          {
            subjectType: 'user',
            subjectId: 'u1',
            displayName: '张三',
            includeSubDepartments: false,
            createdAt: 't',
            scopeDepartmentId: 'd1',
            scopeDepartmentName: '华东销售部',
            scopeIncludeChildren: true,
          },
          {
            subjectType: 'user',
            subjectId: 'u1',
            displayName: '张三',
            includeSubDepartments: false,
            createdAt: 't',
            scopeDepartmentId: 'd2',
            scopeDepartmentName: '华南销售部',
            scopeIncludeChildren: false,
          },
        ]}
        onUnbind={() => {}}
      />,
    )
    expect(html).toContain('负责 华东销售部 及下级部门')
    expect(html).toContain('负责 华南销售部')
  })

  it('漂移：无差异时提示一致；有差异时列出并标注阻止项', async () => {
    expect(await renderHtml(<DriftView d={{ snapshotNo: 3, differences: [], blocking: false, text: '' }} />)).toContain(
      '数据库结构与快照一致',
    )
    const html = await renderHtml(
      <DriftView
        d={{
          snapshotNo: 3,
          differences: [{ kind: 'missing', object: 'customer', name: 'ix_name', blocking: true }],
          blocking: true,
          text: '',
        }}
      />,
      'en-US',
    )
    expect(html).toContain('Missing')
    expect(html).toContain('ix_name')
  })

  it('应用设置：显示阶段与实际阶段（min）', async () => {
    const html = await renderHtml(
      <AppSettingsView
        app="crm"
        mcp={{ stage: 'write' }}
        policies={[{ clientId: 'agent-1', maxStage: 'readonly' }]}
        canManagePolicies={false}
      />,
    )
    expect(html).toContain('可写')
    expect(html).toContain('agent-1')
    expect(html).toContain('只读')
    expect(html).toContain('/studio/crm/advanced/dsl')
  })

  it('应用设置：工具披露方式与提示用业务语言，不显示 DSL 路径与取值', async () => {
    const html = await renderHtml(
      <AppSettingsView
        app="crm"
        mcp={{ stage: 'readonly', exposure: 'progressive' }}
        policies={undefined}
        canManagePolicies={false}
      />,
    )
    expect(html).toContain('按需检索')
    expect(html).not.toContain('progressive')
    expect(html).not.toContain('Application.spec')
  })
  it('所属公司：平台管理员可选择（ADR-095），其他人只读显示公司名', async () => {
    const companies = [
      { id: 'c1', name: '集团总部' },
      { id: 'c2', name: '华东公司', parentCompanyId: 'c1' },
    ]
    const editable = await renderHtml(
      <AppCompanyView companyId="c2" companies={companies} canEdit busy={false} onChange={() => {}} />,
    )
    expect(editable).toContain('所属公司')
    expect(editable).toContain('data-testid="app-company-select"')
    expect(editable).toContain('华东公司')
    const ro = await renderHtml(
      <AppCompanyView companyId="c2" companies={companies} canEdit={false} busy={false} onChange={() => {}} />,
    )
    expect(ro).toContain('华东公司')
    expect(ro).not.toContain('data-testid="app-company-select"')
    const none = await renderHtml(
      <AppCompanyView companyId={null} companies={companies} canEdit={false} busy={false} onChange={() => {}} />,
    )
    expect(none).toContain('未归属公司')
  })
})
