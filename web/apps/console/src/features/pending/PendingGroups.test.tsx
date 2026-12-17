import type { MePendingOutput } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { PendingGroups } from './PendingGroups.tsx'

const data: MePendingOutput = {
  total: 3,
  assistant: {
    count: 1,
    items: [
      {
        conversationId: 'c1',
        taskId: 't1',
        conversationTitle: '整理客户',
        kind: 'confirm',
        title: '助理需要你确认：在客户关系管理里新建客户',
        since: '2026-12-15T08:00:00Z',
        expiresAt: '2026-12-15T16:00:00Z',
      },
    ],
  },
  confirmations: {
    count: 1,
    items: [
      {
        id: 'cf1',
        title: '在客户关系管理里删除客户',
        clientName: 'Claude 桌面版',
        source: 'client',
        risk: 'high',
        expiresAt: '2026-12-15T09:00:00Z',
        createdAt: '2026-12-15T08:50:00Z',
      },
    ],
  },
  todos: { count: 1, approvals: 1, items: [] },
  browser: { count: 0 },
}

describe('待我处理分组（ADR-246）', () => {
  it('助理在等你 → 对话任务卡片；待你确认 → 确认页；不出现能力 ID', async () => {
    const html = await renderHtml(<PendingGroups data={data} />)
    expect(html).toContain('助理在等你')
    expect(html).toContain('助理需要你确认：在客户关系管理里新建客户')
    expect(html).toContain('/assistant/c/c1?task=t1')
    expect(html).toContain('待你确认')
    expect(html).toContain('/confirm/cf1')
    expect(html).toContain('来自 Claude 桌面版')
    expect(html).toContain('高风险')
    expect(html).not.toContain('platform.')
    expect(html).not.toContain('data-zk="pending-browser"')
  })
  it('助理在等你有多条时只第一个用主色实心按钮，其余用次要按钮（一屏一个主按钮）', async () => {
    const first = data.assistant.items[0]
    if (!first) throw new Error('测试夹具缺少助理等待项')
    const two: MePendingOutput = {
      ...data,
      assistant: {
        count: 2,
        items: [
          first,
          {
            ...first,
            taskId: 't2',
            conversationId: 'c2',
            title: '助理需要你确认：给客户张三发邮件',
          },
        ],
      },
      confirmations: { count: 0, items: [] },
    }
    const html = await renderHtml(<PendingGroups data={two} />)
    expect((html.match(/data-action="pending-go"/g) ?? []).length).toBe(2)
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
    // 第一个仍是主按钮
    expect(html).toMatch(/ant-btn-primary[^>]*data-action="pending-go"|data-action="pending-go"[^>]*ant-btn-primary/)
  })

  it('没有助理等待、确认与浏览器请求时不渲染', async () => {
    const empty = { ...data, total: 1, assistant: { count: 0, items: [] }, confirmations: { count: 0, items: [] } }
    expect(await renderHtml(<PendingGroups data={empty} />)).not.toContain('pending-groups')
  })
})
