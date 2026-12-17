import { describe, expect, it } from 'vitest'
import { editResource, listResources } from './source.ts'
import { columnsOf, defaultTypeConfig, newView, setColumns, setViewProp, setViewType } from './view.ts'

const OBJ = {
  kind: 'Object',
  metadata: { name: 'o', title: 'O' },
  spec: {
    titleField: 'name',
    schema: {
      properties: Object.fromEntries([
        ['name', { type: 'string', title: '名称' }],
        ['stage', { type: 'string', title: '阶段', oneOf: [{ const: 'a' }] }],
        ['due', { type: 'string', format: 'date', title: '到期' }],
        ...Array.from({ length: 8 }, (_, i) => [`f${i}`, { type: 'string', title: `F${i}` }]),
      ]),
    },
  },
} as never

const VIEW = `kind: View
metadata: {name: v, title: V}
spec:
  object: o
  type: table   # 列表
  table:
    columns: [name, {field: stage, width: 120}]
  sort:
    - {field: updated_at, dir: desc}
`
const spec = (src: string) => ((listResources(src)[0]?.value ?? {}) as { spec: Record<string, unknown> }).spec

describe('视图（第 5.11 节）', () => {
  it('defaultTypeConfig：table 取前 8 个字段；kanban 取第一个 enum 字段；calendar 取第一个日期字段', () => {
    expect(defaultTypeConfig('table', OBJ)).toEqual({
      columns: ['name', 'stage', 'due', 'f0', 'f1', 'f2', 'f3', 'f4'],
    })
    expect(defaultTypeConfig('kanban', OBJ)).toEqual({ groupBy: 'stage', card: ['name'] })
    expect(defaultTypeConfig('calendar', OBJ)).toEqual({ startField: 'due', titleField: 'name' })
    expect(defaultTypeConfig('dashboard', OBJ)).toEqual({ widgets: [] })
    expect(defaultTypeConfig('detail', OBJ)).toEqual({ sections: [{ type: 'fields' }, { type: 'history' }] })
  })

  it('setViewType 只保留与 type 对应的专属配置键', () => {
    const out = editResource(VIEW, 0, (d) => setViewType(d, 'kanban', OBJ))
    const s = spec(out)
    expect(s.type).toBe('kanban')
    expect(s.table).toBeUndefined()
    expect(s.kanban).toEqual({ groupBy: 'stage', card: ['name'] })
    expect(out).toContain('# 列表')
  })

  it('columnsOf / setColumns：保留列宽', () => {
    expect(columnsOf(spec(VIEW) as never)).toEqual([{ field: 'name' }, { field: 'stage', width: 120 }])
    const out = editResource(VIEW, 0, (d) => setColumns(d, [{ field: 'stage', width: 100 }, { field: 'due' }]))
    expect((spec(out).table as { columns: unknown }).columns).toEqual([{ field: 'stage', width: 100 }, 'due'])
  })

  it('setViewProp 设置 filter / sort / actions；空值删除', () => {
    const out = editResource(VIEW, 0, (d) => {
      setViewProp(d, ['actions'], ['win'])
      setViewProp(d, ['sort'], [])
    })
    expect(spec(out).actions).toEqual(['win'])
    expect(spec(out).sort).toBeUndefined()
  })

  it('newView 生成带默认配置的视图', () => {
    expect(newView('paas.example.com/v1', 'o_board', '看板', OBJ, 'kanban')).toEqual({
      apiVersion: 'paas.example.com/v1',
      kind: 'View',
      metadata: { name: 'o_board', title: '看板' },
      spec: { object: 'o', type: 'kanban', kanban: { groupBy: 'stage', card: ['name'] } },
    })
  })
})
