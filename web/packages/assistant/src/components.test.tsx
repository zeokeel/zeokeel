import type { AssistantPart, DslProposal } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import type { ProposalView } from './accept.ts'
import { DiffView } from './DiffView.tsx'
import { HistoryList } from './HistoryList.tsx'
import { NotConfigured } from './NotConfigured.tsx'
import { ProposalCard } from './ProposalCard.tsx'
import { ToolCallCard } from './ToolCallCard.tsx'
import { renderHtml } from './testing.tsx'

type ToolPart = Extract<AssistantPart, { type: 'tool_call' }>

const proposal: DslProposal = {
  id: 'c1:4',
  summary: '为客户新增 "行业" 字段',
  baseContentHash: 'h0',
  candidateHash: 'h1',
  items: [
    {
      id: 'Object/customer',
      kind: 'Object',
      name: 'customer',
      resourceId: 'obj_1',
      title: '客户',
      group: 'model',
      change: 'modified',
      before: 'a: 1',
      after: 'a: 2',
      afterHash: 'x',
      requires: [],
    },
    {
      id: 'View/customer_by_industry',
      kind: 'View',
      name: 'customer_by_industry',
      title: '按行业',
      group: 'ui',
      change: 'added',
      after: 'x: <b>y</b>',
      afterHash: 'y',
      requires: ['Object/customer'],
    },
  ],
  validation: { errors: [], warnings: [] },
  plan: {
    risk: 'medium',
    text: '计划文本',
    executable: true,
    changes: [],
    plan: { app: 'crm', risk: 'medium', steps: [], notes: null, blocked: null },
    contentHash: 'h1',
  },
  fixRounds: 0,
  publishCapability: 'crm.dsl.publish',
}

const pending: ProposalView = {
  states: { 'Object/customer': 'pending', 'View/customer_by_industry': 'pending' },
  stale: false,
  operable: true,
  anyAccepted: false,
  allAccepted: false,
}

describe('DiffView', () => {
  it('显示增删行与折叠提示，内容按纯文本输出', async () => {
    const html = await renderHtml(<DiffView before={'a\nb'} after={'a\n<i>c</i>'} />)
    expect(html).toContain('data-op="del"')
    expect(html).toContain('data-op="add"')
    expect(html).toContain('&lt;i&gt;c&lt;/i&gt;')
  })
})

describe('ProposalCard（v2：逐项接受）', () => {
  it('迁移计划的业务摘要在折叠区外直接显示（ADR-040）', async () => {
    const html = await renderHtml(
      <ProposalCard
        proposal={{
          ...proposal,
          plan: { ...(proposal.plan as NonNullable<DslProposal['plan']>), summary: '本次发布：新增 1 个字段' },
        }}
        view={pending}
      />,
    )
    expect(html).toContain('本次发布：新增 1 个字段')
    expect(html).not.toContain('计划文本')
  })

  it('显示说明、按组的变更清单（默认全选）、迁移计划与 "全部接受"', async () => {
    const html = await renderHtml(
      <ProposalCard
        proposal={proposal}
        view={pending}
        onAccept={async () => {}}
        renderPlan={(p) => <div data-testid="plan">{p.text}</div>}
      />,
    )
    expect(html).toContain('为客户新增 &quot;行业&quot; 字段')
    expect(html).toContain('客户')
    expect(html).toContain('按行业')
    expect(html).toContain('数据模型')
    expect(html).toContain('迁移计划与风险')
    expect(html).toContain('已选 2 / 2')
    expect(html).toMatch(/data-action="accept"[^>]*>[\s\S]*?全部接受/)
    expect(html).not.toMatch(/data-action="accept"[^>]*disabled/)
  })

  it('有未能自动修复的错误：提示问题数、"继续修复" 与 "仍然接受"', async () => {
    const html = await renderHtml(
      <ProposalCard
        proposal={{
          ...proposal,
          fixRounds: 3,
          validation: { errors: [{ resource: 'Object/customer', line: 3, message: '字段名重复' }], warnings: [] },
        }}
        view={pending}
        onAccept={async () => {}}
        onSend={() => {}}
      />,
    )
    expect(html).toContain('有 1 个问题未能自动修复')
    expect(html).toContain('字段名重复')
    expect(html).toContain('继续修复')
    expect(html).toContain('仍然接受')
    expect(html).toContain('已自动修复 3 轮')
  })

  it('生成中断（ADR-037）：提示未完成、原因与尚缺的部分，提供 "继续生成"，仍可接受', async () => {
    const interrupted = {
      ...proposal,
      incomplete: ['对象 customer 没有 Form', '没有 Navigation'],
      interrupted: { code: 'unavailable' as const, message: '模型服务出错：HTTP 500', retryable: true },
    }
    const html = await renderHtml(
      <ProposalCard proposal={interrupted} view={pending} onAccept={async () => {}} onSend={() => {}} />,
    )
    expect(html).toContain('data-zk="proposal-interrupted"')
    expect(html).toContain('生成未完成')
    expect(html).toContain('模型服务出错：HTTP 500')
    expect(html).toContain('对象 customer 没有 Form')
    expect(html).toContain('没有 Navigation')
    expect(html).toContain('继续生成')
    expect(html).toContain('全部接受')

    const en = await renderHtml(
      <ProposalCard proposal={interrupted} view={pending} onAccept={async () => {}} onSend={() => {}} />,
      'en-US',
    )
    expect(en).toContain('Generation did not finish')
    expect(en).toContain('Continue generating')

    // 只读（不是最新）时不提供 "继续生成"
    const ro = await renderHtml(<ProposalCard proposal={interrupted} />)
    expect(ro).toContain('生成未完成')
    expect(ro).not.toContain('继续生成')
    // 正常结束的提议不显示
    expect(await renderHtml(<ProposalCard proposal={proposal} view={pending} />)).not.toContain('生成未完成')
  })

  it('已过期：只读，提供 "基于最新草稿重新生成"', async () => {
    const html = await renderHtml(
      <ProposalCard
        proposal={proposal}
        view={{
          ...pending,
          stale: true,
          operable: false,
          states: { ...pending.states, 'Object/customer': 'diverged' },
        }}
        onAccept={async () => {}}
        onSend={() => {}}
      />,
    )
    expect(html).toContain('已过期')
    expect(html).toContain('基于最新草稿重新生成')
    expect(html).toMatch(/data-action="accept"[^>]*disabled/)
  })

  it('已接受的项显示 "已接受"，可 "撤销接受"', async () => {
    const html = await renderHtml(
      <ProposalCard
        proposal={proposal}
        view={{
          ...pending,
          states: { 'Object/customer': 'accepted', 'View/customer_by_industry': 'accepted' },
          anyAccepted: true,
          allAccepted: true,
        }}
        onAccept={async () => {}}
        onUndo={async () => {}}
      />,
    )
    expect(html).toContain('已接受')
    expect(html).toContain('撤销接受')
    expect(html).toContain('已全部接受')
  })

  it('不是最新的提议（只读）：不显示操作', async () => {
    const html = await renderHtml(<ProposalCard proposal={proposal} view={{ ...pending, operable: false }} />)
    expect(html).not.toContain('data-action="accept"')
  })
})

describe('ToolCallCard', () => {
  const part: ToolPart = { type: 'tool_call', id: 't1', tool: 'dsl.get', args: { kind: 'Object' } }

  it('调用中 / 完成 / 失败', async () => {
    expect(await renderHtml(<ToolCallCard part={part} />)).toContain('调用中')
    expect(await renderHtml(<ToolCallCard part={{ ...part, ok: true, result: { a: 1 } }} />)).toContain('完成')
    const failed = await renderHtml(
      <ToolCallCard part={{ ...part, ok: false, error: { code: 'forbidden', message: '无权限', retryable: false } }} />,
    )
    expect(failed).toContain('失败')
    expect(failed).toContain('无权限')
    expect(failed).toContain('读取已发布的配置')
  })

  it('工具名按业务语言显示，不直接显示内部工具名（ADR-040）', async () => {
    const plan = await renderHtml(<ToolCallCard part={{ ...part, tool: 'dsl_draft_plan' }} />)
    expect(plan).toContain('评估发布影响')
    expect(plan).not.toContain('dsl_draft_plan')
    const other = await renderHtml(<ToolCallCard part={{ ...part, tool: 'workflow.run' }} />)
    expect(other).toContain('调用平台能力')
    expect(other).not.toContain('workflow.run')
  })

  it('对象的查询与统计显示为 "查询数据" / "统计数据"（数据问答，第 14.10 节）', async () => {
    const q = await renderHtml(<ToolCallCard part={{ ...part, tool: 'customer.query' }} />)
    expect(q).toContain('查询数据')
    expect(await renderHtml(<ToolCallCard part={{ ...part, tool: 'customer_query' }} />)).toContain('查询数据')
    expect(await renderHtml(<ToolCallCard part={{ ...part, tool: 'contract.aggregate' }} />)).toContain('统计数据')
  })

  it('结果带业务摘要时在卡片上直接显示摘要（ADR-040）', async () => {
    const html = await renderHtml(
      <ToolCallCard
        part={{
          ...part,
          tool: 'dsl_draft_plan',
          ok: true,
          result: { summary: '本次发布：新增 1 个字段，不影响已有数据。', text: 'ALTER TABLE x ADD COLUMN y text' },
        }}
      />,
    )
    expect(html).toContain('本次发布：新增 1 个字段，不影响已有数据。')
    expect(html).not.toContain('ALTER TABLE')
  })

  it('需要确认时显示 "去确认" 按钮（由用户在确认对话框中完成）', async () => {
    const html = await renderHtml(
      <ToolCallCard
        part={{ ...part, ok: false, confirmation: { confirmationId: 'c', confirmUrl: '/confirm/c', expiresAt: 'z' } }}
        onConfirm={() => {}}
      />,
    )
    expect(html).toContain('需要你确认')
    expect(html).toContain('去确认')
  })
})

describe('NotConfigured', () => {
  it('显示 "助手未配置" 与设置入口', async () => {
    const html = await renderHtml(<NotConfigured settingsHref="/admin/settings" />)
    expect(html).toContain('助手未配置')
    expect(html).toContain('href="/admin/settings"')
    expect(await renderHtml(<NotConfigured />)).not.toContain('href=')
  })
})

describe('HistoryList', () => {
  it('列出会话并标记当前会话', async () => {
    const html = await renderHtml(
      <HistoryList
        items={[
          { id: 'c1', title: '加字段', updatedAt: '2026-12-10T00:00:00Z' },
          { id: 'c2', title: '', updatedAt: '2026-12-09T00:00:00Z' },
        ]}
        current="c1"
        onOpen={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(html).toContain('加字段')
    expect(html).toContain('未命名会话')
    expect(html).toMatch(/data-current="true"[^>]*>[\s\S]*加字段/)
  })

  it('会话项可用键盘打开（role=button、可聚焦），当前项用主题色浅底（深色模式可读）', async () => {
    const html = await renderHtml(
      <HistoryList
        items={[{ id: 'c1', title: '加字段', updatedAt: 'z' }]}
        current="c1"
        onOpen={() => {}}
        onDelete={() => {}}
      />,
    )
    const item = html.match(/<li[^>]*data-current="true"[^>]*>/)?.[0] ?? ''
    expect(item).toContain('role="button"')
    expect(item).toContain('tabindex="0"')
    expect(item).toContain('var(--zk-color-primary-bg-subtle')
    expect(item).not.toContain('rgba(22, 119, 255')
  })

  it('没有会话时提示', async () => {
    expect(await renderHtml(<HistoryList items={[]} onOpen={() => {}} onDelete={() => {}} />)).toContain('还没有会话')
  })
})
