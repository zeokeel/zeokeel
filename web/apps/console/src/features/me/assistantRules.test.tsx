import type { AutoRule } from '@zeokeel/api-client'
import { App } from 'antd'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AutoRuleHitsView, AutoRulesView } from './AssistantRulesPage.tsx'
import { nav } from './routes.tsx'

const rule = (over: Partial<AutoRule> = {}): AutoRule => ({
  id: 'r1',
  scope: 'object',
  label: '客户关系管理 · 新建/修改客户',
  covers: ['新建客户', '修改客户'],
  createdAt: '2026-12-01T02:00:00Z',
  expiresAt: '2027-03-01T02:00:00Z',
  expired: false,
  lastUsedAt: '2026-12-14T02:00:00Z',
  useCount: 3,
  ...over,
})
const noop = () => {}
const on = { enabled: true, maxRisk: 'medium' as const }

describe('助理自动执行规则页（/me/assistant-rules，ADR-265）', () => {
  it('列出规则：范围、包含的操作、有效期、最近自动执行；撤销与查看记录', async () => {
    const html = await renderHtml(
      <App>
        <AutoRulesView
          items={[
            rule(),
            rule({ id: 'r2', scope: 'capability', label: '客户关系管理 · 新建客户', expired: true, lastUsedAt: null }),
          ]}
          policy={on}
          onRevoke={noop}
          onHits={noop}
        />
      </App>,
    )
    expect(html).toContain('客户关系管理 · 新建/修改客户')
    expect(html).toContain('这类操作')
    expect(html).toContain('包括：新建客户、修改客户')
    expect(html).toContain('有效期至')
    expect(html).toContain('共 3 次')
    expect(html).toContain('仅这一个操作')
    expect(html).toContain('已过期')
    expect(html).toContain('还没有自动执行过')
    expect(html).toContain('data-zk="row-actions"')
    expect(html).toContain('data-action="auto-rule-hits"')
    expect(html).not.toContain('crm.customer')
  })

  it('空状态告诉员工在哪里设置；管理员暂停或只允许低风险时给出说明', async () => {
    expect(await renderHtml(<AutoRulesView items={[]} policy={on} onRevoke={noop} onHits={noop} />)).toContain(
      '可以在确认卡上选',
    )
    const paused = await renderHtml(
      <AutoRulesView items={[rule()]} policy={{ enabled: false, maxRisk: 'medium' }} onRevoke={noop} onHits={noop} />,
    )
    expect(paused).toContain('管理员已暂停助理自动执行规则')
    const low = await renderHtml(
      <AutoRulesView items={[rule()]} policy={{ enabled: true, maxRisk: 'low' }} onRevoke={noop} onHits={noop} />,
    )
    expect(low).toContain('只允许低风险操作自动执行')
  })

  it('命中记录：时间、操作、去对话', async () => {
    const html = await renderHtml(
      <AutoRuleHitsView items={[{ at: '2026-12-14T02:00:00Z', title: '新建客户', conversationId: 'c1' }]} />,
    )
    expect(html).toContain('新建客户')
    expect(html).toContain('href="/assistant/c/c1"')
    expect(await renderHtml(<AutoRuleHitsView items={[]} />)).toContain('还没有自动执行记录')
  })

  it('"我的" 导航有入口（有个人助理时）', () => {
    const item = nav.find((n) => n.key === 'assistant-rules')
    expect(item?.path).toBe('/me/assistant-rules')
    expect(item?.requires).toEqual({ capability: 'platform.assistant.personal.chat' })
  })
})
