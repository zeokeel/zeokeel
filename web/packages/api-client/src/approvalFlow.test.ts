import { describe, expect, it } from 'vitest'
import {
  approvalFlow,
  approverFieldsArgs,
  laneProgress,
  missingApproverFields,
  returnTargetsOf,
} from './approvalFlow.ts'
import type { ApprovalDetail, ApprovalTaskItem } from './platform.ts'

const task = (p: Partial<ApprovalTaskItem> & { taskId: string }): ApprovalTaskItem => ({
  instanceId: 'i1',
  status: 'pending',
  ...p,
})

// 报销：逐级上级（展开为 #1、#2）→ 部门与财务并行会审（抄送发起人）→ CFO（可填付款日期）
const detail: ApprovalDetail = {
  instance: {
    id: 'i1',
    title: '报销审批',
    status: 'running',
    currentStep: 'dept_and_finance',
    initiatorId: 'u0',
    createdAt: '2026-12-01T01:00:00Z',
  },
  steps: [
    {
      name: 'line_managers#1',
      title: '直属上级逐级审批',
      chainOf: 'line_managers',
      chainLevel: 1,
      mode: 'single',
      assignees: [{ kind: 'managerChain', value: 'self.owner_id' }],
      status: 'done',
    },
    {
      name: 'line_managers#2',
      title: '直属上级逐级审批',
      mode: 'single',
      assignees: [{ kind: 'managerChain', value: 'self.owner_id' }],
      status: 'done',
    },
    {
      name: 'dept_and_finance',
      title: '部门与财务会审',
      mode: 'single',
      assignees: [],
      join: 'all',
      parallel: [
        {
          name: 'dept',
          title: '部门负责人',
          mode: 'single',
          status: 'done',
          assignees: [{ kind: 'departmentLeader', value: 'self.cost_department' }],
        },
        {
          name: 'finance',
          title: '财务 BP',
          mode: 'any',
          status: 'active',
          assignees: [{ kind: 'roleInDepartment', value: 'finance_bp' }],
        },
      ],
      cc: [{ kind: 'field', value: 'owner_id' }],
      ccOn: 'finished',
      status: 'active',
    },
    {
      name: 'cfo',
      title: 'CFO 审批',
      mode: 'single',
      conditional: true,
      assignees: [{ kind: 'position', value: 'CFO' }],
      editableFields: ['pay_method', 'pay_date'],
      approverRequired: ['pay_date'],
      status: 'pending',
    },
  ],
  tasks: [
    task({ taskId: 'a1', step: 'line_managers#1', assigneeId: 'm1', status: 'approved', comment: '同意' }),
    task({ taskId: 'a2', step: 'line_managers#2', assigneeId: 'm2', status: 'approved', delegatedFrom: 'm2x' }),
    task({ taskId: 'b1', step: 'dept_and_finance', branch: 'dept', assigneeId: 'd1', status: 'approved' }),
    task({ taskId: 'b2', step: 'dept_and_finance', branch: 'finance', assigneeId: 'f1', status: 'pending' }),
    task({ taskId: 'b3', step: 'dept_and_finance', branch: 'finance', assigneeId: 'f2', status: 'pending' }),
    task({ taskId: 'v1', step: 'dept_and_finance', branch: 'finance', assigneeId: 'f1', status: 'superseded' }),
    task({
      taskId: 'v2',
      step: 'dept_and_finance',
      branch: 'dept',
      assigneeId: 'd0',
      status: 'approved',
      superseded: true,
    }),
    task({ taskId: 'c1', step: 'dept_and_finance', kind: 'cc', assigneeId: 'u9', status: 'pending' }),
  ],
  returnTargets: [{ step: 'initiator' }, { step: 'line_managers#1', title: '直属上级逐级审批' }],
}

describe('approvalFlow（审批链视图模型）', () => {
  const flow = approvalFlow(detail, 'f2')

  it('发起人作为第一个节点，之后按执行顺序', () => {
    expect(flow.initiator).toEqual({ userId: 'u0', at: '2026-12-01T01:00:00Z' })
    expect(flow.nodes.map((n) => n.key)).toEqual(['line_managers', 'dept_and_finance', 'cfo'])
  })

  it('逐级上级的子节点合并为一个节点，每级一条（按 chainOf 或名字中的 #）', () => {
    const chain = flow.nodes[0]
    expect(chain?.kind).toBe('chain')
    expect(chain?.title).toBe('直属上级逐级审批')
    expect(chain?.state).toBe('done')
    expect(chain?.lanes.map((l) => [l.level, l.people.map((p) => [p.userId, p.state])])).toEqual([
      [1, [['m1', 'approved']]],
      [2, [['m2', 'approved']]],
    ])
    expect(chain?.lanes[1]?.people[0]?.delegatedFrom).toBe('m2x')
    expect(chain?.lanes[0]?.people[0]?.comment).toBe('同意')
  })

  it('并行分支：每个分支一条，带分支状态与汇合方式；被退回作废的任务单独列出', () => {
    const par = flow.nodes[1]
    expect(par?.kind).toBe('parallel')
    expect(par?.join).toBe('all')
    expect(par?.state).toBe('active')
    expect(par?.lanes.map((l) => [l.key, l.title, l.mode, l.state])).toEqual([
      ['dept', '部门负责人', 'single', 'done'],
      ['finance', '财务 BP', 'any', 'active'],
    ])
    expect(par?.lanes[1]?.people.map((p) => [p.userId, p.state, p.mine])).toEqual([
      ['f1', 'pending', false],
      ['f2', 'pending', true],
    ])
    expect(par?.voided.map((p) => [p.taskId, p.state])).toEqual([
      ['v1', 'superseded'],
      ['v2', 'superseded'],
    ])
  })

  it('抄送：已生成的抄送任务按人列出，未生成时显示抄送规则', () => {
    expect(flow.nodes[1]?.cc).toEqual([expect.objectContaining({ userId: 'u9', state: 'pending' })])
    expect(flow.nodes[1]?.ccOn).toBe('finished')
    expect(flow.nodes[2]?.cc).toEqual([])
  })

  it('还没到的步骤按审批人规则显示（等待中），并带出可填写字段与条件标记', () => {
    const cfo = flow.nodes[2]
    expect(cfo?.state).toBe('pending')
    expect(cfo?.conditional).toBe(true)
    expect(cfo?.editableFields).toEqual(['pay_method', 'pay_date'])
    expect(cfo?.lanes[0]?.people).toEqual([
      expect.objectContaining({ state: 'waiting', spec: { kind: 'position', value: 'CFO' } }),
    ])
  })

  it('没有 steps 时由任务推出（旧后端）', () => {
    const { steps: _s, ...old } = detail
    const f = approvalFlow(
      { ...old, tasks: [task({ taskId: 'x', step: 'manager', assigneeId: 'm1', status: 'approved' })] },
      'u0',
    )
    expect(f.nodes.map((n) => [n.key, n.kind, n.state])).toEqual([['manager', 'step', 'done']])
  })
})

describe('laneProgress（会签 / 或签进度）', () => {
  it('会签需全部同意；或签一人同意即可；转交与作废不计', () => {
    const people = [
      { key: '1', state: 'approved' as const },
      { key: '2', state: 'pending' as const },
      { key: '3', state: 'transferred' as const },
    ]
    expect(laneProgress('all', people)).toEqual({ approved: 1, total: 2, need: 2 })
    expect(laneProgress('any', people)).toEqual({ approved: 1, total: 2, need: 1 })
    expect(laneProgress('single', people)).toEqual({ approved: 1, total: 2, need: 1 })
  })
})

describe('returnTargetsOf（可退回节点）', () => {
  it('取后端给出的已完成节点，标题优先用步骤标题，发起人单列', () => {
    expect(returnTargetsOf(detail)).toEqual([
      { step: 'initiator', title: '', initiator: true },
      { step: 'line_managers#1', title: '直属上级逐级审批', level: 1, initiator: false },
    ])
  })
  it('没有给出时为空（不允许退回）', () => {
    const { returnTargets: _r, ...d } = detail
    expect(returnTargetsOf(d)).toEqual([])
  })
})

describe('审批人填写字段', () => {
  const schema = {
    type: 'object',
    required: ['pay_date'],
    properties: { pay_method: { type: 'string' }, pay_date: { type: 'string', format: 'date' } },
  }
  it('missingApproverFields：必填但没填的字段', () => {
    expect(missingApproverFields(schema, { pay_method: 'bank' })).toEqual(['pay_date'])
    expect(missingApproverFields(schema, { pay_date: '2026-12-20' })).toEqual([])
    expect(missingApproverFields(undefined, {})).toEqual([])
  })
  it('approverFieldsArgs：只提交 schema 中的字段，空值不提交', () => {
    expect(approverFieldsArgs(schema, { pay_method: '', pay_date: '2026-12-20', other: 1 })).toEqual({
      pay_date: '2026-12-20',
    })
    expect(approverFieldsArgs(undefined, { a: 1 })).toBeUndefined()
    expect(approverFieldsArgs(schema, {})).toBeUndefined()
  })
})
