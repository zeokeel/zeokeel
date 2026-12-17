import { type ApprovalView, approvalView } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ApprovalDetailView, recordSummary, substitutedForName } from './ApprovalViews.tsx'

const names: Record<string, string> = { u1: '张三', u2: '李四', u3: '王五' }
const nameOf = (id: string | null | undefined) => (id ? (names[id] ?? id) : '')

const view: ApprovalView = approvalView(
  {
    instance: {
      id: 'i1',
      approval: 'big_deal',
      title: '大额审批',
      status: 'running',
      currentStep: 'manager',
      initiatorId: 'u1',
      objectId: 'obj_deal',
      recordId: 'r1',
      createdAt: '2026-12-10T00:00:00Z',
    },
    tasks: [
      {
        taskId: 't0',
        instanceId: 'i1',
        step: 'manager',
        assigneeId: 'u3',
        status: 'rejected',
        comment: '<script>x</script>',
      },
      { taskId: 't1', instanceId: 'i1', step: 'manager', assigneeId: 'u2', status: 'pending' },
    ],
    record: { id: 'r1', name: '记录一', amount: 12 },
  },
  'u2',
)

describe('ApprovalDetailView（审批详情与决策）', () => {
  it('显示审批、发起人、步骤、任务、意见与记录摘要，意见按纯文本', async () => {
    const html = await renderHtml(
      <ApprovalDetailView view={view} nameOf={nameOf} onDecide={() => {}} onWithdraw={() => {}} />,
    )
    for (const s of ['大额审批', '张三', 'manager', '李四', '王五', '记录一', 'amount', '12', '审批中']) {
      expect(html).toContain(s)
    }
    expect(html).toContain('&lt;script&gt;')
    expect(html).not.toContain('<script>')
  })
  it('有本人待办时显示同意 / 拒绝；可撤回时显示撤回', async () => {
    const html = await renderHtml(
      <ApprovalDetailView view={view} nameOf={nameOf} onDecide={() => {}} onWithdraw={() => {}} />,
    )
    expect(html).toContain('data-action="approve"')
    expect(html).toContain('data-action="reject"')
    expect(html).not.toContain('data-action="withdraw"')
    const { myTaskId: _, ...rest } = view
    const other = await renderHtml(
      <ApprovalDetailView
        view={{ ...rest, canWithdraw: true }}
        nameOf={nameOf}
        onDecide={() => {}}
        onWithdraw={() => {}}
      />,
    )
    expect(other).not.toContain('data-action="approve"')
    expect(other).toContain('data-action="withdraw"')
  })
  it('实例不在进行中时不显示操作', async () => {
    const html = await renderHtml(
      <ApprovalDetailView
        view={{ ...view, status: 'approved', canWithdraw: true }}
        nameOf={nameOf}
        onDecide={() => {}}
        onWithdraw={() => {}}
      />,
    )
    expect(html).not.toContain('data-action="approve"')
    expect(html).not.toContain('data-action="withdraw"')
    expect(html).toContain('已通过')
  })
})

describe('代审批（测试版中原审批人不是成员，任务改派给发起人，第 6.20.6 节）', () => {
  it('任务带 substitutedFor 时在审批人旁显示 "代 XXX 审批"', async () => {
    const v = approvalView(
      {
        instance: {
          id: 'i1',
          approval: 'big_deal',
          title: '大额审批',
          status: 'running',
          currentStep: 'manager',
          initiatorId: 'u1',
          objectId: 'obj_deal',
          recordId: 'r1',
          createdAt: '2026-12-10T00:00:00Z',
        },
        tasks: [
          {
            taskId: 't9',
            instanceId: 'i1',
            step: 'manager',
            assigneeId: 'u1',
            status: 'pending',
            substitutedFor: 'u3',
          },
        ],
        record: null,
      },
      'u1',
    )
    const html = await renderHtml(
      <ApprovalDetailView view={v} nameOf={nameOf} onDecide={() => {}} onWithdraw={() => {}} />,
    )
    expect(html).toContain('代 王五 审批')
  })
  it('substitutedForName：没有代审批时为空', () => {
    expect(substitutedForName({ substitutedFor: null }, nameOf)).toBe('')
    expect(substitutedForName({ substitutedFor: 'u2' }, nameOf)).toBe('李四')
  })
})

describe('recordSummary：审批中的记录摘要与明细（ADR-060，第 11.5 节）', () => {
  const schema = {
    type: 'object' as const,
    properties: {
      title: { type: 'string', title: '标题' },
      level: { type: 'string', title: '等级', oneOf: [{ const: 'a', title: '一级' }] },
      lines: {
        type: 'array',
        title: '报销明细',
        items: {
          type: 'object',
          properties: { item: { type: 'string', title: '事项' }, amount: { type: 'string', title: '金额' } },
        },
        'x-zeokeel-composition': { name: 'lines' },
      },
    },
  }
  const record = {
    id: 'r1',
    title: '差旅',
    level: 'a',
    lines: [
      { id: 'l1', item: '机票', amount: '1200.00' },
      { id: 'l2', item: '酒店', amount: '600.00' },
    ],
  }

  it('有 schema 时按显示名；明细为表格（不含 id）', () => {
    const s = recordSummary(record, schema)
    expect(s.fields).toEqual([
      { key: 'title', label: '标题', value: '差旅' },
      { key: 'level', label: '等级', value: '一级' },
    ])
    expect(s.tables).toEqual([
      {
        key: 'lines',
        title: '报销明细',
        columns: [
          { key: 'item', label: '事项' },
          { key: 'amount', label: '金额' },
        ],
        rows: [
          { key: 'l1', cells: { item: '机票', amount: '1200.00' } },
          { key: 'l2', cells: { item: '酒店', amount: '600.00' } },
        ],
      },
    ])
  })

  it('没有 schema 时用字段名；对象数组仍显示为表格', () => {
    const s = recordSummary(record)
    expect(s.fields.map((f) => f.label)).toEqual(['title', 'level'])
    expect(s.tables[0]?.title).toBe('lines')
    expect(s.tables[0]?.columns.map((c) => c.key)).toEqual(['item', 'amount'])
  })

  it('详情中显示明细表格与行数', async () => {
    const html = await renderHtml(
      <ApprovalDetailView
        view={{ ...view, record }}
        schema={schema}
        nameOf={nameOf}
        onDecide={() => {}}
        onWithdraw={() => {}}
      />,
    )
    expect(html).toContain('报销明细（共 2 行）')
    expect(html).toContain('机票')
    expect(html).toContain('data-approval-lines="lines"')
  })
})

describe('M3：审批链、退回、填写字段、委托代审（第 12.3.7 节）', () => {
  const m3 = approvalView(
    {
      instance: { id: 'i2', title: '报销审批', status: 'running', currentStep: 'cfo', initiatorId: 'u1' },
      steps: [
        { name: 'lm#1', title: '直属上级逐级审批', mode: 'single', assignees: [], status: 'done' },
        {
          name: 'cfo',
          title: 'CFO 审批',
          mode: 'single',
          assignees: [],
          status: 'active',
          editableFields: ['pay_date'],
        },
      ],
      tasks: [
        { taskId: 'a1', instanceId: 'i2', step: 'lm#1', assigneeId: 'u3', status: 'approved' },
        { taskId: 'a2', instanceId: 'i2', step: 'cfo', assigneeId: 'u2', status: 'pending', delegatedFrom: 'u3' },
      ],
      returnTargets: [{ step: 'initiator' }, { step: 'lm#1' }],
      fieldSchema: {
        type: 'object',
        required: ['pay_date'],
        properties: { pay_date: { type: 'string', format: 'date', title: '付款日期' } },
      },
    },
    'u2',
  )

  it('详情用审批链展示进度：逐级、当前审批人、本人标记', async () => {
    const html = await renderHtml(
      <ApprovalDetailView view={m3} userId="u2" nameOf={nameOf} onDecide={() => {}} onWithdraw={() => {}} />,
    )
    expect(html).toContain('data-zk="approval-flow"')
    expect(html).toContain('第 1 级')
    expect(html).toContain('CFO 审批')
    expect(html).toContain('（我）')
  })

  it('委托代审时提示原审批人', async () => {
    const html = await renderHtml(
      <ApprovalDetailView view={m3} userId="u2" nameOf={nameOf} onDecide={() => {}} onWithdraw={() => {}} />,
    )
    expect(html).toContain('这条审批原本由 王五 处理，因其委托由你代审')
  })

  it('有可退回节点时显示 "退回"；有填写字段时显示 "需要你填写" 与字段', async () => {
    const html = await renderHtml(
      <ApprovalDetailView
        view={m3}
        userId="u2"
        nameOf={nameOf}
        onDecide={() => {}}
        onWithdraw={() => {}}
        onReturn={() => {}}
      />,
    )
    expect(html).toContain('data-action="return"')
    expect(html).toContain('需要你填写')
    expect(html).toContain('付款日期')
    const { returnTargets: _r, fieldSchema: _f, ...plain } = m3
    const none = await renderHtml(
      <ApprovalDetailView
        view={plain}
        userId="u2"
        nameOf={nameOf}
        onDecide={() => {}}
        onWithdraw={() => {}}
        onReturn={() => {}}
      />,
    )
    expect(none).not.toContain('data-action="return"')
    expect(none).not.toContain('需要你填写')
  })
})

describe('转交、加签、指定审批人（第 11.5.2 节第 7、9 条，ADR-110）', () => {
  const noop = () => {}
  it('本人有待办且给出处理函数时显示 "转交""加签"', async () => {
    const html = await renderHtml(
      <ApprovalDetailView
        view={view}
        nameOf={nameOf}
        onDecide={noop}
        onWithdraw={noop}
        onTransfer={noop}
        onAddSigner={noop}
      />,
    )
    expect(html).toContain('data-action="transfer"')
    expect(html).toContain('data-action="add-signer"')
    // 两个汉字的按钮 antd 会在字间加空格
    expect(html).toMatch(/转\s?交/)
    expect(html).toMatch(/加\s?签/)
  })
  it('没有处理函数（无能力）或没有本人待办时不显示', async () => {
    const without = await renderHtml(
      <ApprovalDetailView view={view} nameOf={nameOf} onDecide={noop} onWithdraw={noop} />,
    )
    expect(without).not.toContain('data-action="transfer"')
    expect(without).not.toContain('data-action="add-signer"')
    const { myTaskId: _, ...rest } = view
    const notMine = await renderHtml(
      <ApprovalDetailView
        view={rest}
        nameOf={nameOf}
        onDecide={noop}
        onWithdraw={noop}
        onTransfer={noop}
        onAddSigner={noop}
      />,
    )
    expect(notMine).not.toContain('data-action="transfer"')
  })
  const suspended: ApprovalView = {
    ...view,
    status: 'suspended',
    currentStep: 'finance',
    steps: [{ name: 'finance', title: '财务审批', status: 'active' }],
  }
  it('挂起的审批：提示在哪一步找不到审批人；不显示同意 / 拒绝', async () => {
    const { myTaskId: _, ...rest } = suspended
    const html = await renderHtml(<ApprovalDetailView view={rest} nameOf={nameOf} onDecide={noop} onWithdraw={noop} />)
    expect(html).toContain('data-zk="approval-suspended"')
    expect(html).toContain('审批已暂停：没有找到审批人')
    expect(html).toContain('「财务审批」这一步按规则没有可以审批的人')
    expect(html).not.toContain('data-action="reassign"')
    expect(html).not.toContain('data-action="approve"')
  })
  it('应用管理员（给出 onReassign）可指定审批人', async () => {
    const html = await renderHtml(
      <ApprovalDetailView view={suspended} nameOf={nameOf} onDecide={noop} onWithdraw={noop} onReassign={noop} />,
    )
    expect(html).toContain('data-action="reassign"')
    expect(html).toContain('你是应用管理员，可以指定审批人让审批继续')
  })
})
