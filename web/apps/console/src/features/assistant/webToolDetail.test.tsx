import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import type { ChatEntry } from './personalAssistant.ts'
import { ReplyCitations, WebToolDetail, WebToolTitle } from './WebToolDetail.tsx'

const tool = (over: Partial<ChatEntry>): ChatEntry => ({
  id: 'tool:t1:c1',
  kind: 'tool',
  taskId: 't1',
  callId: 'c1',
  ...over,
})

describe('对话中的联网步骤（ADR-271）', () => {
  it('搜索：标题带条数；展开列出来源链接（新窗口）', async () => {
    const e = tool({
      title: '搜索：差旅标准',
      toolStatus: 'ok',
      web: {
        kind: 'search',
        query: '差旅标准',
        count: 2,
        sources: [
          { title: '差旅标准 2026', url: 'https://a.example/1', publishedAt: '2026-12-01' },
          { title: '住宿说明', url: 'http://intra/2' },
        ],
      },
    })
    const title = await renderHtml(<WebToolTitle entry={e} fallback="x" />)
    expect(title).toContain('搜索：差旅标准（2 条结果）')
    const html = await renderHtml(<WebToolDetail entry={e} />)
    expect(html).toContain('查看来源')
    expect(html).toContain('href="https://a.example/1"')
    expect(html).toContain('target="_blank"')
    expect(html).toContain('rel="noopener noreferrer"')
    expect(html).toContain('2026-12-01')
  })

  it('读取网页：有标题显示标题，否则显示域名；展开显示地址与状态', async () => {
    const e = tool({
      title: '读取网页：intra',
      toolStatus: 'ok',
      web: { kind: 'fetch', url: 'http://intra/policy', site: 'intra', title: '差旅制度', status: 200 },
    })
    expect(await renderHtml(<WebToolTitle entry={e} fallback="x" />)).toContain('读取网页：差旅制度')
    const html = await renderHtml(<WebToolDetail entry={e} />)
    expect(html).toContain('href="http://intra/policy"')
    expect(html).toContain('200')
    const noTitle = tool({
      title: '读取网页：intra',
      web: { kind: 'fetch', url: 'http://intra/a', site: 'intra', status: 404 },
    })
    expect(await renderHtml(<WebToolTitle entry={noTitle} fallback="x" />)).toContain('读取网页：intra')
  })

  it('非联网步骤：标题原样、无详情', async () => {
    expect(await renderHtml(<WebToolTitle entry={tool({ title: '查询客户' })} fallback="x" />)).toContain('查询客户')
    expect(await renderHtml(<WebToolDetail entry={tool({ title: '查询客户' })} />)).toBe('')
  })
})

describe('回复引用的来源（ADR-481）', () => {
  it('回复下方列出来源链接（复用来源列表，新窗口打开）；没有引用时不显示', async () => {
    const e: ChatEntry = {
      id: 'assistant:t1:1',
      kind: 'assistant',
      taskId: 't1',
      text: '晴',
      citations: [
        { title: '上海天气', url: 'https://w.example/sh' },
        { title: 'b.example', url: 'https://b.example/t' },
      ],
    }
    const html = await renderHtml(<ReplyCitations entry={e} />)
    expect(html).toContain('data-zk="chat-citations"')
    expect(html).toContain('data-zk="chat-citations-summary"')
    expect(html).toContain('有 2 个来源')
    expect(html).toContain('href="https://w.example/sh"')
    expect(html).toContain('上海天气')
    expect(html).toContain('rel="noopener noreferrer"')
    expect(await renderHtml(<ReplyCitations entry={{ ...e, citations: undefined }} />)).toBe('')
  })
})
