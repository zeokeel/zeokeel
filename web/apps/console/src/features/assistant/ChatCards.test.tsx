import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { FormChatCard, ListChatCard, RecordChatCard, StepCards } from './ChatCards.tsx'
import type { ChatEntry } from './personalAssistant.ts'

// 对话卡片（ADR-275～277）：记录 / 列表 / 图表卡片与嵌入表单的呈现（内容来自员工身份读取的缓存数据）。

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const manifest = {
  app: { key: 'crm', title: '客户关系管理', branding: { title: '客户关系管理' } },
  objects: {
    customer: {
      title: '客户',
      titleField: 'name',
      stateMachine: { field: 'status', transitions: [] },
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称' },
          status: {
            type: 'string',
            title: '状态',
            oneOf: [
              { const: 'active', title: '合作中' },
              { const: 'lost', title: '已流失' },
            ],
          },
          level: {
            type: 'string',
            title: '等级',
            oneOf: [
              { const: 'a', title: '重要' },
              { const: 'b', title: '普通' },
            ],
          },
          city: { type: 'string', title: '城市' },
        },
      },
    },
  },
}

function wrap(qc: QueryClient, node: ReactNode) {
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <App>{node}</App>
      </RendererProvider>
    </QueryClientProvider>
  )
}

function seeded() {
  const qc = new QueryClient()
  qc.setQueryData(['manifest', 'crm'], manifest)
  return qc
}

describe('RecordChatCard', () => {
  it('应用 · 对象、标题、状态标签、关键字段（业务化）、"已更新" 角标与 "打开"', async () => {
    const qc = seeded()
    qc.setQueryData(['chat-card-record', 'crm', 'customer', 'r1', []], {
      id: 'r1',
      name: '华东建设',
      status: 'active',
      level: 'a',
      city: '上海',
    })
    const html = await renderHtml(
      wrap(
        qc,
        <RecordChatCard card={{ type: 'record', app: 'crm', object: 'customer', recordId: 'r1', verb: 'update' }} />,
      ),
    )
    expect(html).toContain('客户关系管理 · 客户')
    expect(html).toContain('华东建设')
    expect(html).toContain('合作中')
    expect(html).toContain('重要')
    expect(html).toContain('上海')
    expect(html).toContain('已更新')
    expect(html).toContain('href="/a/crm/objects/customer/r1"')
    expect(html).not.toContain('>r1<')
  })

  it('读取中显示骨架，不显示 ID', async () => {
    const html = await renderHtml(
      wrap(seeded(), <RecordChatCard card={{ type: 'record', app: 'crm', object: 'customer', recordId: 'r9' }} />),
    )
    expect(html).toContain('data-status="loading"')
    expect(html).not.toContain('r9<')
  })
})

describe('ListChatCard', () => {
  it('共 N 条、前几条每行标题与关键字段、"在应用中查看全部" 带查询条件', async () => {
    const qc = seeded()
    qc.setQueryData(['chat-card-list', 'crm', 'customer', ['r1', 'r2'], 2], {
      items: [
        { id: 'r2', name: '华北物流', status: 'lost', level: 'b' },
        { id: 'r1', name: '华东建设', status: 'active', level: 'a' },
      ],
      hasMore: false,
    })
    const filter = { field: 'level', op: 'eq', value: 'a' }
    const html = await renderHtml(
      wrap(
        qc,
        <ListChatCard
          card={{
            type: 'list',
            app: 'crm',
            object: 'customer',
            recordIds: ['r1', 'r2'],
            count: 12,
            hasMore: true,
            filter,
          }}
        />,
      ),
    )
    expect(html).toContain('12 条以上')
    expect(html.indexOf('华东建设')).toBeLessThan(html.indexOf('华北物流'))
    expect(html).toContain('在应用中查看全部')
    expect(html).toContain(
      `href="/a/crm/objects/customer?filter=${encodeURIComponent(JSON.stringify(filter)).replaceAll('%', '%')}`,
    )
  })

  it('0 条：没有符合条件的记录', async () => {
    const html = await renderHtml(
      wrap(seeded(), <ListChatCard card={{ type: 'list', app: 'crm', object: 'customer', recordIds: [], count: 0 }} />),
    )
    expect(html).toContain('没有符合条件的记录')
  })
})

describe('StepCards 与图表卡片', () => {
  it('步骤之后出现图表卡片（助理整理的数据）', async () => {
    const steps: ChatEntry[] = [
      {
        id: 'tool:t1:c1',
        kind: 'tool',
        taskId: 't1',
        toolStatus: 'ok',
        card: {
          type: 'chart',
          chart: {
            source: 'model',
            kind: 'bar',
            title: '各区域销售额',
            data: { categories: ['华东', '华北'], series: [{ name: '销售额', values: [12, 8] }] },
          },
        },
      },
    ]
    const html = await renderHtml(wrap(seeded(), <StepCards steps={steps} />))
    expect(html).toContain('data-zk="chat-chart-card"')
    expect(html).toContain('各区域销售额')
    expect(html).toContain('由助理整理')
  })
})

describe('FormChatCard', () => {
  const form = {
    id: 'form_1_1',
    title: '补充客户信息',
    description: '填好后我来新建',
    capabilityTitle: '新建客户',
    submitLabel: '交给助理',
    schema: {
      type: 'object',
      properties: { name: { type: 'string', title: '名称' }, city: { type: 'string', title: '城市' } },
      required: ['name'],
    },
    values: { city: '上海' },
  }
  const entry: ChatEntry = {
    id: 'question:t1:c1',
    kind: 'question',
    taskId: 't1',
    callId: 'c1',
    questions: [{ id: 'form_1_1', text: '补充客户信息', kind: 'form' }],
    form,
  }

  it('表单：标题、说明、用途、字段与预填值、主次按钮', async () => {
    const html = await renderHtml(wrap(seeded(), <FormChatCard entry={entry} />))
    expect(html).toContain('补充客户信息')
    expect(html).toContain('填好后我来新建')
    expect(html).toContain('用于：新建客户')
    expect(html).toContain('名称')
    expect(html).toContain('value="上海"')
    expect(html).toContain('交给助理')
    expect(html).toContain('不填了')
  })

  it('已提交：折叠为摘要', async () => {
    const html = await renderHtml(
      wrap(seeded(), <FormChatCard entry={{ ...entry, answered: true, answerSummary: '名称 · 城市' }} />),
    )
    expect(html).toContain('data-answered="true"')
    expect(html).toContain('已提交')
    expect(html).toContain('名称 · 城市')
    expect(html).not.toContain('交给助理')
  })
})
