import { describe, expect, it } from 'vitest'
import { groupByColumn, kanbanQueryArgs, type StateMachine, transitionFor } from './kanban.ts'
import type { ObjectSchema } from './schema.ts'

const sm: StateMachine = {
  field: 'stage',
  initial: 'lead',
  transitions: [
    { name: 'qualify', title: '确认需求', from: ['lead'], to: 'requirement' },
    { name: 'win', title: '赢单', from: ['quoting', 'negotiating'], to: 'won', requiredFields: ['contract_file'] },
    { name: 'lose', title: '输单', from: ['*'], to: 'lost' },
  ],
}
const all = new Set(['qualify', 'win', 'lose'])

describe('transitionFor（看板拖动 = 执行对应流转，第 12.3.2 节）', () => {
  it('找到 from 包含当前状态、to 为目标列的流转', () => {
    expect(transitionFor(sm, 'lead', 'requirement', all)?.name).toBe('qualify')
    expect(transitionFor(sm, 'quoting', 'won', all)?.name).toBe('win')
  })

  it('"*" 表示除 to 以外的所有状态', () => {
    expect(transitionFor(sm, 'requirement', 'lost', all)?.name).toBe('lose')
    expect(transitionFor(sm, 'lost', 'lost', all)).toBeUndefined()
  })

  it('不存在对应流转、或当前用户没有该能力时不允许放置', () => {
    expect(transitionFor(sm, 'lead', 'won', all)).toBeUndefined()
    expect(transitionFor(sm, 'lead', 'requirement', new Set(['lose']))).toBeUndefined()
  })
})

describe('groupByColumn', () => {
  it('按状态字段分列，未知值不显示', () => {
    const g = groupByColumn(
      [
        { id: '1', stage: 'lead' },
        { id: '2', stage: 'won' },
        { id: '3', stage: 'x' },
      ],
      'stage',
      ['lead', 'won', 'lost'],
    )
    expect(g.get('lead')?.map((r) => r.id)).toEqual(['1'])
    expect(g.get('won')?.map((r) => r.id)).toEqual(['2'])
    expect(g.get('lost')).toEqual([])
  })
})

describe('kanbanQueryArgs（看板卡片中的引用字段显示被引用记录的标题）', () => {
  const schema: ObjectSchema = {
    type: 'object',
    properties: {
      name: { type: 'string', title: '名称' },
      customer: { type: 'string', format: 'uuid', title: '客户', 'x-zeokeel-ref': { object: 'customer' } },
      stage: { type: 'string', title: '阶段', enum: ['lead', 'won'] },
    },
  }
  it('查询卡片字段与分组字段，并展开卡片中的引用字段', () => {
    const args = kanbanQueryArgs(schema, ['name', 'customer'], 'stage', undefined)
    expect(args).toEqual({ fields: ['name', 'customer', 'stage'], expand: ['customer'], limit: 200 })
  })
  it('没有引用字段时不带 expand；带上过滤条件', () => {
    const filter = { field: 'stage', op: 'eq', value: 'lead' }
    expect(kanbanQueryArgs(schema, ['name'], 'stage', filter)).toEqual({
      fields: ['name', 'stage'],
      limit: 200,
      filter,
    })
  })
})
