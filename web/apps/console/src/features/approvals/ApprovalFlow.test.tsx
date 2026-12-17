import { type ApprovalDetail, approvalFlow } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ApprovalFlowView } from './ApprovalFlow.tsx'

const names: Record<string, string> = {
  u0: '张三',
  m1: '李四',
  m2: '王五',
  m2x: '钱七',
  d1: '赵六',
  f1: '孙八',
  f2: '周九',
  u9: '吴十',
}
const nameOf = (id: string | null | undefined) => (id ? (names[id] ?? id) : '')

const detail: ApprovalDetail = {
  instance: { id: 'i1', status: 'running', initiatorId: 'u0', createdAt: '2026-12-01T01:00:00Z' },
  steps: [
    {
      name: 'lm#1',
      title: '直属上级逐级审批',
      mode: 'single',
      assignees: [{ kind: 'managerChain', value: 'self.owner_id' }],
      status: 'done',
    },
    {
      name: 'lm#2',
      title: '直属上级逐级审批',
      mode: 'single',
      assignees: [{ kind: 'managerChain', value: 'self.owner_id' }],
      status: 'done',
    },
    {
      name: 'df',
      title: '部门与财务会审',
      mode: 'single',
      assignees: [],
      join: 'all',
      parallel: [
        { name: 'dept', title: '部门负责人', mode: 'single', status: 'done', assignees: [] },
        { name: 'fin', title: '财务 BP', mode: 'any', status: 'active', assignees: [] },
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
      editableFields: ['pay_date'],
      status: 'pending',
    },
  ],
  tasks: [
    { taskId: 'a1', instanceId: 'i1', step: 'lm#1', assigneeId: 'm1', status: 'approved', comment: '情况属实' },
    { taskId: 'a2', instanceId: 'i1', step: 'lm#2', assigneeId: 'm2', status: 'approved', delegatedFrom: 'm2x' },
    { taskId: 'b1', instanceId: 'i1', step: 'df', branch: 'dept', assigneeId: 'd1', status: 'approved' },
    { taskId: 'b2', instanceId: 'i1', step: 'df', branch: 'fin', assigneeId: 'f1', status: 'pending' },
    { taskId: 'b3', instanceId: 'i1', step: 'df', branch: 'fin', assigneeId: 'f2', status: 'pending' },
    { taskId: 'v1', instanceId: 'i1', step: 'df', branch: 'fin', assigneeId: 'f1', status: 'superseded' },
    { taskId: 'c1', instanceId: 'i1', step: 'df', kind: 'cc', assigneeId: 'u9', status: 'pending' },
  ],
}

describe('ApprovalFlowView（审批链：谁审过、谁在审、谁还没审）', () => {
  it('发起人、逐级上级每级一行、委托代审标识与意见', async () => {
    const html = await renderHtml(
      <ApprovalFlowView flow={approvalFlow(detail, 'f2')} nameOf={nameOf} instanceStatus="running" />,
    )
    for (const s of ['提交申请', '张三', '直属上级逐级审批', '第 1 级', '第 2 级', '李四', '王五', '情况属实']) {
      expect(html).toContain(s)
    }
    expect(html).toContain('代 钱七 审批（委托）')
    expect(html).toContain('data-flow-node="lm"')
    expect(html).toContain('data-state="done"')
  })

  it('并行分支：汇合方式、分支名、或签进度、本人标记', async () => {
    const html = await renderHtml(
      <ApprovalFlowView flow={approvalFlow(detail, 'f2')} nameOf={nameOf} instanceStatus="running" />,
    )
    for (const s of [
      '并行审批：全部分支通过后进入下一步',
      '部门负责人',
      '财务 BP',
      '或签：任一人同意即可',
      '0/2 人已同意',
      '正在审批',
      '周九',
      '（我）',
    ]) {
      expect(html).toContain(s)
    }
    expect(html).toContain('data-lane="fin"')
    expect(html).toContain('data-person-state="pending"')
  })

  it('抄送人与时机；退回作废的记录单独列出', async () => {
    const html = await renderHtml(
      <ApprovalFlowView flow={approvalFlow(detail, 'f2')} nameOf={nameOf} instanceStatus="running" />,
    )
    expect(html).toContain('抄送')
    expect(html).toContain('吴十')
    expect(html).toContain('未读')
    expect(html).toContain('审批结束后抄送')
    expect(html).toContain('退回前的审批（已作废）')
  })

  it('还没到的步骤按规则显示"还没轮到"，带条件与需填写字段', async () => {
    const html = await renderHtml(
      <ApprovalFlowView
        flow={approvalFlow(detail, 'f2')}
        nameOf={nameOf}
        instanceStatus="running"
        fieldLabel={(f) => (f === 'pay_date' ? '付款日期' : f)}
      />,
    )
    for (const s of ['CFO 审批', '「CFO」岗位', '还没轮到', '满足条件时才需审批', '审批人需填写：付款日期', '未开始']) {
      expect(html).toContain(s)
    }
  })
})
