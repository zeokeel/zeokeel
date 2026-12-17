import { Form } from 'antd'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { HandoverPreviewView, HandoverReportView } from './HandoverPage.tsx'
import { LdapSyncFields } from './LdapSyncFields.tsx'
import { OidcSyncFields } from './OidcSyncFields.tsx'
import { PositionsTable } from './PositionsPage.tsx'
import { ReportingLineView, UserDepartmentsCell } from './UsersPage.tsx'

const nameOf = (id: string | null | undefined) => ({ u1: '张三', u2: '李四' })[id ?? ''] ?? ''

describe('岗位与职级', () => {
  it('列出岗位、职级、在任人数；已归档的标注且不能再归档', async () => {
    const html = await renderHtml(
      <PositionsTable
        rows={[
          { id: 'p1', code: 'CFO', name: '财务总监', level: 7, status: 'active', holderCount: 1 },
          { id: 'p2', code: 'OLD', name: '旧岗位', level: 2, status: 'archived', holderCount: 0 },
        ]}
        onEdit={() => {}}
        onArchive={() => {}}
      />,
    )
    expect(html).toContain('财务总监')
    expect(html).toContain('7 级')
    expect(html).toContain('已归档')
    // 归档收在行内 "更多" 菜单中（ADR-135）
    expect(html.match(/data-action="row-more"/g)?.length).toBe(1)
  })
  it('没有岗位时提示先建岗位', async () => {
    const html = await renderHtml(<PositionsTable rows={[]} onEdit={() => {}} onArchive={() => {}} />)
    expect(html).toContain('还没有岗位')
  })
})

describe('用户列表：所属部门', () => {
  it('没有部门时显示「未分配部门」（与岗位「未分配岗位」一致）', async () => {
    const none = await renderHtml(<UserDepartmentsCell departments={[]} />)
    expect(none).toContain('未分配部门')
    const some = await renderHtml(
      <UserDepartmentsCell departments={[{ id: 'd1', name: '销售部', isPrimary: true, title: '经理' }]} />,
    )
    expect(some).toContain('销售部 · 经理')
    expect(some).not.toContain('未分配部门')
  })
})

describe('汇报线', () => {
  it('从直属上级逐级向上显示', async () => {
    const html = await renderHtml(
      <ReportingLineView
        line={[
          { id: 'u2', displayName: '李四' },
          { id: 'u3', displayName: '王五' },
        ]}
      />,
    )
    expect(html).toMatch(/李四[\s\S]*王五/)
  })
  it('没有上级时说明未设置', async () => {
    expect(await renderHtml(<ReportingLineView line={[]} />)).toContain('未设置直属上级')
  })
})

describe('离职交接', () => {
  it('预览：按应用列出将转移的内容、合计，以及需要手工调整的流程', async () => {
    const html = await renderHtml(
      <HandoverPreviewView
        toName="李四"
        fromName="张三"
        apps={[
          { app: 'crm', title: '客户管理', records: 120, tasks: 3, shares: 2, staticRefs: [] },
          { app: 'exp', title: '报销', records: 15, tasks: 0, shares: 0, staticRefs: ['审批 “报销审批” 第 2 步'] },
        ]}
      />,
    )
    expect(html).toContain('将转移给 李四 的内容')
    expect(html).toContain('客户管理')
    expect(html).toContain('合计：记录 135 条、待办 3 个、分享 2 个')
    expect(html).toContain('写死了 张三')
    expect(html).toContain('审批 “报销审批” 第 2 步')
  })
  it('预览为空时说明没有需要交接的内容', async () => {
    const html = await renderHtml(<HandoverPreviewView toName="李四" fromName="张三" apps={[]} />)
    expect(html).toContain('张三 名下没有需要交接的内容')
  })
  it('结果：成功、失败、需人工处理分开显示', async () => {
    const html = await renderHtml(
      <HandoverReportView
        nameOf={nameOf}
        handover={{
          id: 'h1',
          fromUser: 'u1',
          toUser: 'u2',
          scope: { owner: true, tasks: true, shares: true, roleBindings: false },
          status: 'failed',
          createdAt: '2026-12-12T01:00:00Z',
          finishedAt: '2026-12-12T01:05:00Z',
          report: {
            apps: [
              {
                app: 'crm',
                title: '客户管理',
                status: 'succeeded',
                records: { moved: 120, total: 120 },
                tasks: 3,
                shares: 2,
                staticRefs: [],
              },
              {
                app: 'inv',
                title: '库存',
                status: 'failed',
                records: { moved: 10, total: 40 },
                tasks: 0,
                shares: 0,
                staticRefs: ['角色 “仓管” 直接绑定了该员工'],
                error: '数据库超时',
              },
            ],
          },
        }}
      />,
    )
    expect(html).toContain('张三 → 李四')
    expect(html).toContain('部分应用交接失败')
    expect(html).toContain('已完成（1）')
    expect(html).toContain('失败（1）')
    expect(html).toContain('需人工处理（1）')
    expect(html).toContain('数据库超时')
    expect(html).toContain('记录 10/40 条')
    expect(html).toContain('角色 “仓管” 直接绑定了该员工')
  })
  it('进行中显示进度说明', async () => {
    const html = await renderHtml(
      <HandoverReportView
        nameOf={nameOf}
        handover={{
          id: 'h1',
          fromUser: 'u1',
          toUser: 'u2',
          scope: { owner: true, tasks: true, shares: true, roleBindings: false },
          status: 'running',
          createdAt: '2026-12-12T01:00:00Z',
          report: null,
        }}
      />,
    )
    expect(html).toContain('交接中')
    expect(html).toContain('正在逐个应用处理')
  })
})

describe('LDAP 同步配置', () => {
  it('表单以业务语言列出部门来源与离职处理', async () => {
    const html = await renderHtml(
      <Form initialValues={{ ldap: { departmentFrom: 'group', syncEnabled: true } }}>
        <LdapSyncFields />
      </Form>,
    )
    expect(html).toContain('部门来源')
    expect(html).toContain('员工离职时')
    expect(html).toContain('直属上级')
    expect(html).toContain('组过滤器')
    expect(html).not.toMatch(/>[^<]*handoverTo/)
  })
  it('职务与岗位对照以表格编辑，每行职务和岗位编码', async () => {
    const html = await renderHtml(
      <Form
        initialValues={{
          ldap: {
            syncEnabled: true,
            positionMap: [
              { title: '部门经理', code: 'MGR' },
              { title: '总监', code: 'DIR' },
            ],
          },
        }}
      >
        <LdapSyncFields />
      </Form>,
    )
    expect(html).toContain('职务与岗位对照')
    expect(html).toContain('value="部门经理"')
    expect(html).toContain('value="DIR"')
    expect(html).toContain('data-action="add-position-map"')
    expect(html).not.toMatch(/>[^<]*positionMap/)
  })
})

describe('企业微信 / 钉钉组织同步', () => {
  it('开启后显示企业 ID、直属上级来源与离职交接对象', async () => {
    const html = await renderHtml(
      <Form initialValues={{ oidcSync: { syncEnabled: true, provider: 'wecom', handoverTo: 'manager' } }}>
        <OidcSyncFields />
      </Form>,
    )
    expect(html).toContain('企业 ID')
    expect(html).toContain('直属上级取自')
    expect(html).toContain('员工离职时')
    expect(html).toContain('自动把他的内容交接给直属上级')
    expect(html).not.toMatch(/>[^<]*(handoverTo|managerFrom)/)
  })
  it('钉钉不需要企业 ID；未开启时只显示开关', async () => {
    const ding = await renderHtml(
      <Form initialValues={{ oidcSync: { syncEnabled: true, provider: 'dingtalk' } }}>
        <OidcSyncFields />
      </Form>,
    )
    expect(ding).not.toContain('企业 ID')
    const off = await renderHtml(
      <Form initialValues={{ oidcSync: { syncEnabled: false } }}>
        <OidcSyncFields />
      </Form>,
    )
    expect(off).toContain('从企业微信或钉钉同步部门和人员')
    expect(off).not.toContain('员工离职时')
  })
})

describe('交接失败的重试', () => {
  it('失败时给出重试按钮', async () => {
    const html = await renderHtml(
      <HandoverReportView
        nameOf={nameOf}
        onRetry={() => {}}
        retryLabel="重试"
        handover={{
          id: 'h1',
          fromUser: 'u1',
          toUser: 'u2',
          scope: { owner: true, tasks: true, shares: true, roleBindings: false },
          status: 'failed',
          jobId: 'j1',
          createdAt: '2026-12-12T01:00:00Z',
          report: { apps: [] },
        }}
      />,
    )
    expect(html).toContain('data-action="handover-retry"')
    expect(html).toContain('可以重试，已转移的内容不会重复处理')
  })
})
