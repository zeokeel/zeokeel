import { describe, expect, it } from 'vitest'
import { canCancelFlow, flowErrorText, flowListArgs, workflowTitles } from './flowRuns.ts'

describe('自动化流程运行记录（<app>.flow.list / get / cancel，缺口 6，ADR-124）', () => {
  it('只有运行中、等待中的实例可以取消', () => {
    expect(canCancelFlow('running')).toBe(true)
    expect(canCancelFlow('waiting')).toBe(true)
    expect(canCancelFlow('completed')).toBe(false)
    expect(canCancelFlow('faulted')).toBe(false)
    expect(canCancelFlow('cancelled')).toBe(false)
  })

  it('筛选条件 → flow.list 输入：空值不传', () => {
    expect(flowListArgs({})).toEqual({ limit: 100 })
    expect(flowListArgs({ status: 'faulted', workflow: 'win_notify' })).toEqual({
      limit: 100,
      status: 'faulted',
      workflow: 'win_notify',
    })
  })

  it('从已发布的定义中取流程的显示名', () => {
    const content = [
      { kind: 'Application', metadata: { name: 'crm' } },
      { kind: 'Workflow', metadata: { name: 'win_notify', title: '赢单通知' } },
      { kind: 'Workflow', metadata: { name: 'plain' } },
      { kind: 'Object', metadata: { name: 'customer', title: '客户' } },
    ]
    const m = workflowTitles({ resources: content })
    expect([...m.entries()]).toEqual([
      ['win_notify', '赢单通知'],
      ['plain', 'plain'],
    ])
    expect(workflowTitles(null).size).toBe(0)
  })

  it('错误信息：取 message，其次字符串，其余为 JSON 文本', () => {
    expect(flowErrorText({ code: 'forbidden', message: '没有权限' })).toBe('没有权限')
    expect(flowErrorText('超时')).toBe('超时')
    expect(flowErrorText({ code: 'x' })).toBe('{"code":"x"}')
    expect(flowErrorText(null)).toBeUndefined()
  })
})
