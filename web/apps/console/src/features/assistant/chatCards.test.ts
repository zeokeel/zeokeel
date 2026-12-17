import { describe, expect, it } from 'vitest'
import { stepCards } from './chatCards.ts'
import type { ChatEntry } from './personalAssistant.ts'

const step = (id: string, card: ChatEntry['card'], toolStatus: ChatEntry['toolStatus'] = 'ok'): ChatEntry => ({
  id,
  kind: 'tool',
  taskId: 't1',
  toolStatus,
  ...(card ? { card } : {}),
})

describe('stepCards（ADR-275）', () => {
  it('成功步骤的记录 / 列表 / 图表卡片按顺序出现；同一记录只保留最后一张；失败与无卡片步骤不出现', () => {
    const r1 = { type: 'record' as const, app: 'crm', object: 'customer', recordId: 'r1', verb: 'get' }
    const list = { type: 'list' as const, app: 'crm', object: 'customer', recordIds: ['r1'], count: 1 }
    const chart = {
      type: 'chart' as const,
      chart: { source: 'model' as const, kind: 'bar' as const, data: { categories: ['a'], series: [] } },
    }
    const cards = stepCards([
      step('s1', r1),
      step('s2', list),
      step('s3', { ...r1, verb: 'update' }),
      step('s4', chart),
      step('s5', { type: 'record', app: 'crm', object: 'customer', recordId: 'r2' }, 'error'),
      step('s6', undefined),
      step('s7', { type: 'file', path: 'a.txt' }),
    ])
    expect(cards.map((c) => c.key)).toEqual(['list:s2', 'record:crm/customer/r1', 'chart:s4'])
    expect(cards[1]?.card.verb).toBe('update')
  })
})
