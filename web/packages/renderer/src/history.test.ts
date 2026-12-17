import { describe, expect, it } from 'vitest'
import { historyItems, historyLabelTargets, labelHistoryValue } from './history.ts'
import type { StateMachineInfo } from './manifest.ts'
import type { ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    status: { type: 'string', title: '状态', enum: ['draft', 'repairing'] },
    asset: { type: 'string', format: 'uuid', title: '设备', 'x-zeokeel-ref': { object: 'asset' } },
    handler: { type: 'string', format: 'uuid', title: '处理人', 'x-zeokeel-type': 'user' },
    secret: { type: 'string', title: '密', 'x-zeokeel-access': 'none' },
  },
}
const sm: StateMachineInfo = {
  field: 'status',
  transitions: [{ name: 'send_repair', title: '送修', from: ['draft'], to: 'repairing' }],
}

describe('historyItems（变更历史的显示模型）', () => {
  it('新建汇总为一条 "创建了记录"，字段明细可展开（不含空值与系统字段）', () => {
    const [h] = historyItems(
      [
        {
          id: 'h1',
          at: '2026-12-01T08:00:00Z',
          actor_id: 'u1',
          action: 'create',
          changes: { name: [null, 'A'], status: [null, 'draft'], owner_id: [null, 'u1'], asset: [null, ''] },
        },
      ],
      schema,
      sm,
    )
    expect(h?.kind).toBe('create')
    expect(h?.changes.map((c) => c.field)).toEqual(['name', 'status'])
  })

  it('流转显示 DSL 中的流转标题；隐藏系统字段与无读权限字段', () => {
    const [h] = historyItems(
      [
        {
          id: 'h2',
          at: 't',
          actor_id: 'u1',
          action: 'transition',
          transition: 'send_repair',
          changes: {
            status: ['draft', 'repairing'],
            updated_at: ['a', 'b'],
            row_version: [1, 2],
            secret: ['x', 'y'],
          },
        },
      ],
      schema,
      sm,
    )
    expect(h?.kind).toBe('change')
    expect(h?.transitionTitle).toBe('送修')
    expect(h?.changes.map((c) => c.field)).toEqual(['status'])
    expect(h?.changes[0]?.title).toBe('状态')
  })

  it('未知流转名原样；转移负责人时保留 owner_id 并按人员显示', () => {
    const [a, b] = historyItems(
      [
        { id: 'a', at: 't', actor_id: 'u1', action: 'transition', transition: 'x', changes: {} },
        { id: 'b', at: 't', actor_id: 'u1', action: 'assign', changes: { owner_id: ['u1', 'u2'] } },
      ],
      schema,
      sm,
      { ownerTitle: '负责人' },
    )
    expect(a?.transitionTitle).toBe('x')
    expect(b?.changes[0]?.title).toBe('负责人')
    expect(b?.changes[0]?.meta?.type).toBe('user')
  })

  it('historyLabelTargets：操作人与人员字段、引用字段按目标对象分组', () => {
    const items = historyItems(
      [
        {
          id: 'h',
          at: 't',
          actor_id: 'u9',
          action: 'update',
          changes: { asset: ['a1', 'a2'], handler: [null, 'u2'] },
        },
      ],
      schema,
      sm,
    )
    const t = historyLabelTargets(items)
    expect(t.user.sort()).toEqual(['u2', 'u9'])
    expect(t.records).toEqual([{ object: 'asset', ids: ['a1', 'a2'] }])
  })

  it('labelHistoryValue：已知 ID 换成 {id, title}，其余原样', () => {
    const [h] = historyItems(
      [{ id: 'h', at: 't', actor_id: 'u', action: 'update', changes: { asset: ['a1', 'a2'] } }],
      schema,
      sm,
    )
    const c = h?.changes[0]
    if (!c) throw new Error('no change')
    const names = new Map([['a1', '空压机']])
    expect(labelHistoryValue(c, c.old, names)).toEqual({ id: 'a1', title: '空压机' })
    expect(labelHistoryValue(c, c.new, names)).toBe('a2')
  })
})
