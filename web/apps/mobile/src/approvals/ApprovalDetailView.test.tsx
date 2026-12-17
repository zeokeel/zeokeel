import { approvalView, SYSTEM_USER_ID } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { ApprovalDetailView } from './ApprovalDetailView.tsx'

const names: Record<string, string> = { u1: '李四', u2: '王五' }
const nameOf = (id: string | null | undefined) => (id ? (names[id] ?? id) : '')

const v = approvalView(
  {
    instance: {
      id: 'i1',
      approval: 'discount',
      title: '折扣审批',
      status: 'running',
      currentStep: 'director',
      initiatorId: 'u1',
      objectId: 'obj_deal',
      recordId: 'r1',
      createdAt: '2026-12-10T10:00:00Z',
    },
    tasks: [
      { taskId: 't0', instanceId: 'i1', step: 'leader', assigneeId: 'u2', status: 'approved', comment: '<b>同意</b>' },
      { taskId: 't1', instanceId: 'i1', step: 'director', assigneeId: 'u9', status: 'pending' },
    ],
    record: { id: 'r1', name: '大单', amount: '100.00' },
  },
  'u9',
)

describe('ApprovalDetailView', () => {
  it('显示审批、发起人、步骤、审批记录、关联记录摘要；意见按纯文本', async () => {
    const html = await renderHtml(
      <ApprovalDetailView view={v} nameOf={nameOf} onDecide={() => {}} onWithdraw={() => {}} />,
    )
    for (const s of ['折扣审批', '李四', 'leader', 'director', '王五', '大单', 'amount', '100.00']) {
      expect(html).toContain(s)
    }
    expect(html).toContain('&lt;b&gt;同意&lt;/b&gt;')
    expect(html).toContain('data-action="approve"')
    expect(html).toContain('data-action="reject"')
    expect(html).not.toContain('data-action="withdraw"')
  })
  it('没有本人待办时不显示处理按钮；可撤回时显示撤回', async () => {
    const { myTaskId: _, ...rest } = v
    const html = await renderHtml(
      <ApprovalDetailView
        view={{ ...rest, canWithdraw: true }}
        nameOf={nameOf}
        onDecide={() => {}}
        onWithdraw={() => {}}
      />,
    )
    expect(html).not.toContain('data-action="approve"')
    expect(html).toContain('data-action="withdraw"')
  })
})

describe('ApprovalDetailView 系统发起', () => {
  it('流程自动发起（发起人为系统用户）显示"系统（流程自动发起）"而不是 ID', async () => {
    const html = await renderHtml(
      <ApprovalDetailView
        view={{ ...v, initiatorId: SYSTEM_USER_ID }}
        nameOf={nameOf}
        onDecide={() => {}}
        onWithdraw={() => {}}
      />,
    )
    expect(html).toContain('系统（流程自动发起）')
    expect(html).not.toContain('00000000')
  })
})

describe('ApprovalDetailView M3（审批链、退回、填写字段、委托代审）', () => {
  const m3 = approvalView(
    {
      instance: { id: 'i2', title: '报销审批', status: 'running', currentStep: 'df', initiatorId: 'u1' },
      steps: [
        { name: 'lm#1', title: '直属上级逐级审批', mode: 'single', assignees: [], status: 'done' },
        {
          name: 'df',
          title: '部门与财务会审',
          mode: 'single',
          assignees: [],
          status: 'active',
          join: 'all',
          parallel: [
            { name: 'dept', title: '部门负责人', mode: 'single', status: 'done', assignees: [] },
            { name: 'fin', title: '财务', mode: 'any', status: 'active', assignees: [] },
          ],
        },
        {
          name: 'cfo',
          title: 'CFO 审批',
          mode: 'single',
          assignees: [{ kind: 'position', value: 'CFO' }],
          status: 'pending',
        },
      ],
      tasks: [
        { taskId: 'a1', instanceId: 'i2', step: 'lm#1', assigneeId: 'u2', status: 'approved' },
        { taskId: 'b1', instanceId: 'i2', step: 'df', branch: 'dept', assigneeId: 'u2', status: 'approved' },
        {
          taskId: 'b2',
          instanceId: 'i2',
          step: 'df',
          branch: 'fin',
          assigneeId: 'u9',
          status: 'pending',
          delegatedFrom: 'u2',
        },
        { taskId: 'c1', instanceId: 'i2', step: 'df', kind: 'cc', assigneeId: 'u1', status: 'pending' },
      ],
      returnTargets: [{ step: 'initiator' }, { step: 'lm#1' }],
      fieldSchema: {
        type: 'object',
        required: ['pay_date'],
        properties: { pay_date: { type: 'string', title: '付款日期' } },
      },
    },
    'u9',
  )
  it('审批链：逐级、并行分支与或签提示、还没轮到的岗位、抄送', async () => {
    const html = await renderHtml(
      <ApprovalDetailView view={m3} userId="u9" nameOf={nameOf} onDecide={() => {}} onWithdraw={() => {}} />,
    )
    for (const s of [
      '第 1 级',
      '并行审批：全部分支通过后进入下一步',
      '部门负责人',
      '或签：任一人同意即可',
      '「CFO」岗位',
      '还没轮到',
      '抄送',
      '（我）',
    ]) {
      expect(html).toContain(s)
    }
  })
  it('委托代审提示、退回按钮、填写字段', async () => {
    const html = await renderHtml(
      <ApprovalDetailView
        view={m3}
        userId="u9"
        nameOf={nameOf}
        onDecide={() => {}}
        onWithdraw={() => {}}
        onReturn={() => {}}
      />,
    )
    expect(html).toContain('这条审批原本由 王五 处理，因其委托由你代审')
    expect(html).toContain('data-action="return"')
    expect(html).toContain('需要你填写')
    expect(html).toContain('付款日期')
  })
})

describe('ApprovalDetailView 转交、加签、挂起（ADR-110）', () => {
  const noop = () => {}
  it('本人待办且给出处理函数时显示 "转交""加签"', async () => {
    const html = await renderHtml(
      <ApprovalDetailView
        view={v}
        nameOf={nameOf}
        onDecide={noop}
        onWithdraw={noop}
        onTransfer={noop}
        onAddSigner={noop}
      />,
    )
    expect(html).toContain('data-action="transfer"')
    expect(html).toContain('data-action="add-signer"')
    const plain = await renderHtml(<ApprovalDetailView view={v} nameOf={nameOf} onDecide={noop} onWithdraw={noop} />)
    expect(plain).not.toContain('data-action="transfer"')
  })
  it('挂起时提示在哪一步找不到审批人；应用管理员可指定审批人', async () => {
    const { myTaskId: _, ...rest } = v
    const s = {
      ...rest,
      status: 'suspended',
      currentStep: 'director',
      steps: [{ name: 'director', title: '总监审批', status: 'active' as const }],
    }
    const html = await renderHtml(<ApprovalDetailView view={s} nameOf={nameOf} onDecide={noop} onWithdraw={noop} />)
    expect(html).toContain('data-zk="approval-suspended"')
    expect(html).toContain('审批已暂停：没有找到审批人')
    expect(html).toContain('「总监审批」这一步按规则没有可以审批的人')
    expect(html).not.toContain('data-action="reassign"')
    const admin = await renderHtml(
      <ApprovalDetailView view={s} nameOf={nameOf} onDecide={noop} onWithdraw={noop} onReassign={noop} />,
    )
    expect(admin).toContain('data-action="reassign"')
  })
})
