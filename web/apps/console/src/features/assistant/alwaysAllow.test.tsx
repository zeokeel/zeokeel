import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentTaskEvent, type AutoRuleOptions, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AlwaysAllowAction, AlwaysAllowForm, AutoRuleNoticeView, autoRuleOptionsKey } from './AlwaysAllow.tsx'
import { appendUserMessage, applyAgentEvent, buildTaskTimeline, initialConversationState } from './personalAssistant.ts'
import { ThreadEntries } from './ThreadView.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function wrap(qc: QueryClient, node: ReactNode) {
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <App>{node}</App>
      </RendererProvider>
    </QueryClientProvider>
  )
}

const options: AutoRuleOptions = {
  eligible: true,
  scopes: [
    { scope: 'object', label: '客户关系管理 · 新建/修改客户', covers: ['新建客户', '修改客户', '转移客户负责人'] },
    { scope: 'capability', label: '客户关系管理 · 新建客户', covers: ['新建客户'] },
  ],
  days: [30, 90, 180, 365],
  defaultDays: 90,
}

const noop = () => {}

describe('确认卡上的 "总是允许…"（ADR-265）', () => {
  it('表单：两种范围（含覆盖的操作）、有效期默认 90 天、说明删除与定时任务不适用、保存并执行', async () => {
    const html = await renderHtml(
      <AlwaysAllowForm
        options={options}
        scope="object"
        days={90}
        onScope={noop}
        onDays={noop}
        onSave={noop}
        onCancel={noop}
      />,
    )
    expect(html).toContain('以后这类操作直接执行')
    expect(html).toContain('这类操作：客户关系管理 · 新建/修改客户')
    expect(html).toContain('仅这一个操作：客户关系管理 · 新建客户')
    expect(html).toContain('包括：新建客户、修改客户、转移客户负责人')
    expect(html).toContain('90 天')
    expect(html).toContain('删除、高风险和需要你本人确认的操作仍会每次问你')
    expect(html).toContain('data-action="assistant-always-allow-save"')
    expect(html).toContain('保存并执行')
    // 不出现能力 ID
    expect(html).not.toContain('crm.customer')
  })

  it('符合条件时确认卡出现 "总是允许…"；不符合条件（高风险等）时不出现', async () => {
    const qc = new QueryClient()
    qc.setQueryData(autoRuleOptionsKey('cf1'), options)
    const html = await renderHtml(wrap(qc, <AlwaysAllowAction confirmationId="cf1" approve={async () => {}} />))
    expect(html).toContain('data-action="assistant-always-allow"')
    expect(html).toContain('总是允许…')

    const qc2 = new QueryClient()
    qc2.setQueryData(autoRuleOptionsKey('cf2'), { eligible: false, reason: 'risk', scopes: [] })
    const html2 = await renderHtml(wrap(qc2, <AlwaysAllowAction confirmationId="cf2" approve={async () => {}} />))
    expect(html2).not.toContain('assistant-always-allow')
  })
})

describe('对话中的 "按你的规则自动执行"（ADR-266）', () => {
  it('提示：操作标题 + 撤销规则 + 去管理；撤销后显示已撤销', async () => {
    const html = await renderHtml(
      <App>
        <AutoRuleNoticeView title="新建客户" label="客户关系管理 · 新建/修改客户" onRevoke={noop} />
      </App>,
    )
    expect(html).toContain('按你的规则自动执行：新建客户')
    expect(html).toContain('data-action="assistant-auto-rule-revoke"')
    expect(html).toContain('撤销规则')
    expect(html).toContain('href="/me/assistant-rules"')
    const done = await renderHtml(<AutoRuleNoticeView title="新建客户" label="x" revoked onRevoke={noop} />)
    expect(done).toContain('已撤销，下次会先问你')
    expect(done).not.toContain('assistant-auto-rule-revoke')
  })

  it('对话流：auto_rule_applied 事件渲染为一行可撤销提示', async () => {
    let s = appendUserMessage(initialConversationState(), 't1', '按网页资料新建客户')
    s = applyAgentEvent(s, {
      taskId: 't1',
      seq: 3,
      at: '2026-12-15T08:00:03Z',
      type: 'auto_rule_applied',
      payload: { ruleId: 'r1', label: '客户关系管理 · 新建/修改客户', title: '新建客户', callId: 'c1' },
    })
    const html = await renderHtml(wrap(new QueryClient(), <ThreadEntries chat={s} onAnswered={() => {}} />))
    expect(html).toContain('data-code="auto_rule"')
    expect(html).toContain('按你的规则自动执行：新建客户')
  })

  it('任务时间线记录自动执行', () => {
    const ev: AgentTaskEvent = {
      taskId: 't1',
      seq: 4,
      at: '2026-12-15T08:00:04Z',
      type: 'auto_rule_applied',
      payload: { ruleId: 'r1', label: 'L', title: '新建客户' },
    }
    const items = buildTaskTimeline([ev])
    expect(items.map((i) => [i.labelKey, i.params])).toEqual([['autoRule.applied', { title: '新建客户' }]])
  })
})
