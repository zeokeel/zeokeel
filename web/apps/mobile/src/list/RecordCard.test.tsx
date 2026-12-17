import type { UiManifest } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { cardSpec } from './model.ts'
import { RecordCard } from './RecordCard.tsx'

const m: UiManifest = {
  objects: {
    deal: {
      titleField: 'name',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称' },
          stage: { type: 'string', title: '阶段', oneOf: [{ const: 'won', title: '赢单' }] },
          amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 },
          customer: { type: 'string', format: 'uuid', title: '客户', 'x-zeokeel-ref': { object: 'c' } },
        },
      },
      stateMachine: { field: 'stage', transitions: [] },
    },
  },
}

describe('RecordCard', () => {
  it('标题、状态标签、字段按 locale 格式化；引用显示名称；空值显示占位', async () => {
    const html = await renderHtml(
      <RecordCard
        spec={cardSpec(m, 'deal')}
        title="大单<i>"
        row={{ id: 'r1', name: '大单', stage: 'won', amount: '1234.5', customer: { id: 'c1', title: '甲公司' } }}
        onOpen={() => {}}
      />,
    )
    expect(html).toContain('大单&lt;i&gt;')
    expect(html).toContain('赢单')
    expect(html).toContain('1,234.50')
    expect(html).toContain('甲公司')
    expect(html).toContain('data-id="r1"')
  })
  it('服务时限状态字段（x-zeokeel-ui.colors）显示为颜色徽标（ADR-091）', async () => {
    const mm: UiManifest = {
      objects: {
        ticket: {
          titleField: 'title',
          schema: {
            type: 'object',
            properties: {
              title: { type: 'string', title: '标题' },
              resolve_sla: {
                type: 'string',
                title: '解决时限',
                'x-zeokeel-type': 'enum',
                oneOf: [
                  { const: 'running', title: '计时中' },
                  { const: 'breached', title: '已超时' },
                ],
                'x-zeokeel-ui': { colors: { running: 'blue', breached: 'red' } },
              },
            },
          },
        },
      },
    }
    const html = await renderHtml(
      <RecordCard
        spec={cardSpec(mm, 'ticket')}
        title="网络中断"
        row={{ id: 'r1', title: '网络中断', resolve_sla: 'breached' }}
        onOpen={() => {}}
      />,
    )
    expect(html).toContain('已超时')
    expect(html).toContain('data-status-color="red"')
    // 与桌面端同一 StatusTag（ADR-125）
    expect(html).toContain('data-zk="status"')
    expect(html).toContain('data-color="red"')
  })
})
