import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AutoRulePolicyView } from './AutoRulePolicyCard.tsx'

describe('管理员：助理自动执行规则（ADR-265）', () => {
  it('开关、最高风险与全员数量（不显示规则内容）', async () => {
    const html = await renderHtml(
      <AutoRulePolicyView
        policy={{ enabled: true, maxRisk: 'medium', activeRules: 7, users: 3 }}
        onChange={() => {}}
      />,
    )
    expect(html).toContain('data-zk="auto-rule-policy"')
    expect(html).toContain('允许员工设置总是允许')
    expect(html).toContain('低风险和中风险')
    expect(html).toContain('目前 3 位员工设置了 7 条生效中的规则')
    expect(html).toContain('只显示数量，不显示规则内容')
    expect(html).toContain('data-action="auto-rule-policy-enabled"')
  })

  it('助理免确认开关（ADR-500）：默认开启，说明仍会确认的情形', async () => {
    const html = await renderHtml(
      <AutoRulePolicyView
        policy={{ enabled: true, maxRisk: 'medium', autoApprove: true, activeRules: 0, users: 0 }}
        onChange={() => {}}
      />,
    )
    expect(html).toContain('data-action="auto-rule-policy-auto-approve"')
    expect(html).toContain('助理免确认')
    expect(html).toContain('外部系统委托的任务')
  })
})
