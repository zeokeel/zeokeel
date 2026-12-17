import { describe, expect, it } from 'vitest'
import {
  andFilters,
  defaultSavedView,
  fromSpec,
  isDirty,
  layoutColumns,
  type SavedView,
  saveArgs,
  savedViewsFor,
  type TableState,
  toSpec,
  validateSavedView,
} from './savedViews.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称', 'x-zeokeel-id': 'fld_name' },
    stage: { type: 'string', title: '阶段', enum: ['a', 'b'], 'x-zeokeel-id': 'fld_stage' },
    customer_id: {
      type: 'string',
      format: 'uuid',
      'x-zeokeel-type': 'ref',
      'x-zeokeel-ref': { object: 'customer' },
      'x-zeokeel-id': 'fld_cust',
    },
    secret: { type: 'string', 'x-zeokeel-id': 'fld_secret', 'x-zeokeel-access': 'none' },
  },
}

const state: TableState = {
  filter: {
    and: [
      { field: 'stage', op: 'eq', value: 'a' },
      {
        or: [
          { field: 'name', op: 'contains', value: 'x' },
          { not: { field: 'customer_id.level', op: 'eq', value: 'vip' } },
        ],
      },
      { field: 'updated_at', op: 'relative_date', value: 'this_month' },
    ],
  },
  sort: [
    { field: 'stage', dir: 'desc' },
    { field: 'created_at', dir: 'asc' },
  ],
  columns: [{ field: 'name', width: 200 }, { field: 'stage' }],
  pageSize: 100,
}

describe('toSpec', () => {
  it('字段名转换为稳定 ID；系统列保持原名；ref 路径只转换 ref 字段', () => {
    expect(toSpec(state, schema)).toEqual({
      filter: {
        and: [
          { field: 'fld_stage', op: 'eq', value: 'a' },
          {
            or: [
              { field: 'fld_name', op: 'contains', value: 'x' },
              { not: { field: 'fld_cust.level', op: 'eq', value: 'vip' } },
            ],
          },
          { field: 'updated_at', op: 'relative_date', value: 'this_month' },
        ],
      },
      sort: [
        { field: 'fld_stage', desc: true },
        { field: 'created_at', desc: false },
      ],
      columns: [{ field: 'fld_name', width: 200 }, { field: 'fld_stage' }],
      pageSize: 100,
    })
  })
  it('没有过滤时省略 filter；pageSize 不超过 200', () => {
    const s = toSpec({ sort: [], columns: [], pageSize: 500 }, schema)
    expect(s).toEqual({ sort: [], columns: [], pageSize: 200 })
  })
  it('引用不可读或不存在的字段时报错', () => {
    expect(() => toSpec({ sort: [{ field: 'secret', dir: 'asc' }], columns: [] }, schema)).toThrow(/secret/)
    expect(() => toSpec({ sort: [], columns: [{ field: 'nope' }] }, schema)).toThrow(/nope/)
  })
})

describe('fromSpec', () => {
  it('往返转换得到原状态', () => {
    expect(fromSpec(toSpec(state, schema), schema)).toEqual({ state, invalid: false })
  })
  it('引用已删除或不可读字段的项被忽略，并标记 invalid', () => {
    const r = fromSpec(
      {
        filter: {
          and: [
            { field: 'fld_gone', op: 'eq', value: 1 },
            { field: 'fld_stage', op: 'eq', value: 'a' },
            { or: [{ field: 'fld_secret', op: 'eq', value: 1 }] },
            { not: { field: 'fld_gone', op: 'eq', value: 1 } },
          ],
        },
        sort: [{ field: 'fld_secret', desc: true }],
        columns: [{ field: 'fld_gone' }, { field: 'fld_name' }],
      },
      schema,
    )
    expect(r.invalid).toBe(true)
    expect(r.state).toEqual({
      filter: { and: [{ field: 'stage', op: 'eq', value: 'a' }] },
      sort: [],
      columns: [{ field: 'name' }],
    })
  })
  it('过滤全部失效时 filter 为 undefined', () => {
    const r = fromSpec({ filter: { field: 'fld_gone', op: 'eq', value: 1 } }, schema)
    expect(r.state.filter).toBeUndefined()
    expect(r.invalid).toBe(true)
  })
})

const v = (p: Partial<SavedView>): SavedView => ({
  id: 'v1',
  object: 'opp',
  name: '我的',
  spec: {},
  isDefault: false,
  ...p,
})

describe('savedViewsFor / defaultSavedView', () => {
  const all = [
    v({ id: 'a', object: 'opp' }),
    v({ id: 'b', object: 'opp', baseView: 'pipeline', isDefault: true }),
    v({ id: 'c', object: 'cust' }),
    v({ id: 'd', object: 'opp', baseView: null, isDefault: true }),
  ]
  it('按对象与所基于的视图筛选（空表示对象默认列表），按名称排序', () => {
    expect(savedViewsFor(all, 'opp').map((x) => x.id)).toEqual(['a', 'd'])
    expect(savedViewsFor(all, 'opp', 'pipeline').map((x) => x.id)).toEqual(['b'])
    expect(savedViewsFor(undefined, 'opp')).toEqual([])
  })
  it('默认视图', () => {
    expect(defaultSavedView(savedViewsFor(all, 'opp'))?.id).toBe('d')
    expect(defaultSavedView([])).toBeUndefined()
  })
  it('忽略 manifest 中结构不正确的项', () => {
    expect(savedViewsFor([null, 1, { id: 'x' }, v({ id: 'ok' })] as unknown[], 'opp').map((x) => x.id)).toEqual(['ok'])
  })
})

describe('validateSavedView', () => {
  const existing = [v({ id: 'a', name: '甲' }), v({ id: 'b', name: '乙' })]
  it('名称 1–64 个字符', () => {
    expect(validateSavedView({ name: '', spec: {} }, existing)).toBe('nameRequired')
    expect(validateSavedView({ name: '  ', spec: {} }, existing)).toBe('nameRequired')
    expect(validateSavedView({ name: 'x'.repeat(65), spec: {} }, existing)).toBe('nameTooLong')
    expect(validateSavedView({ name: '丙', spec: {} }, existing)).toBeUndefined()
  })
  it('同一对象内名称唯一（覆盖自身除外）', () => {
    expect(validateSavedView({ name: '甲', spec: {} }, existing)).toBe('nameTaken')
    expect(validateSavedView({ id: 'a', name: '甲', spec: {} }, existing)).toBeUndefined()
  })
  it('每个对象最多 50 个', () => {
    const many = Array.from({ length: 50 }, (_, i) => v({ id: `v${i}`, name: `n${i}` }))
    expect(validateSavedView({ name: '新', spec: {} }, many)).toBe('tooMany')
    expect(validateSavedView({ id: 'v1', name: '新', spec: {} }, many)).toBeUndefined()
  })
  it('spec 序列化后不超过 16 KB', () => {
    const big = { filter: { field: 'fld_name', op: 'eq', value: 'x'.repeat(16 * 1024) } }
    expect(validateSavedView({ name: '大', spec: big }, existing)).toBe('specTooLarge')
  })
})

describe('saveArgs', () => {
  it('组装 <app>.view.save 的输入：名称去空白，可选项省略', () => {
    expect(saveArgs({ object: 'opp', name: ' 甲 ', spec: { sort: [] } })).toEqual({
      object: 'opp',
      name: '甲',
      spec: { sort: [] },
    })
    expect(saveArgs({ id: 'a', object: 'opp', baseView: 'pipeline', name: '甲', spec: {}, isDefault: true })).toEqual({
      id: 'a',
      object: 'opp',
      baseView: 'pipeline',
      name: '甲',
      spec: {},
      isDefault: true,
    })
  })
})

describe('isDirty', () => {
  it('当前状态转换后的 spec 与视图的 spec 相同时为 false', () => {
    const spec = toSpec(state, schema)
    expect(isDirty(state, spec, schema)).toBe(false)
    expect(isDirty({ ...state, pageSize: 50 }, spec, schema)).toBe(true)
  })
  it('键顺序不同不算修改', () => {
    const spec = toSpec(state, schema)
    const reordered = { pageSize: spec.pageSize, columns: spec.columns, sort: spec.sort, filter: spec.filter }
    expect(isDirty(state, reordered, schema)).toBe(false)
  })
  it('当前状态含不可用字段时视为已修改', () => {
    expect(isDirty({ sort: [{ field: 'nope', dir: 'asc' }], columns: [] }, {}, schema)).toBe(true)
  })
})

describe('andFilters', () => {
  it('忽略空项；一项时原样返回；多项用 and 合并', () => {
    const a = { field: 'x', op: 'eq', value: 1 }
    const b = { field: 'y', op: 'eq', value: 2 }
    expect(andFilters(undefined, null)).toBeUndefined()
    expect(andFilters(a, undefined)).toBe(a)
    expect(andFilters(a, b)).toEqual({ and: [a, b] })
  })
})

describe('layoutColumns', () => {
  const all = fieldsOf(schema)
  const base = { columns: all.slice(0, 1), widths: { name: 120 } }
  it('没有保存的列设置时沿用视图的列', () => {
    expect(layoutColumns(all, base)).toBe(base)
  })
  it('按保存的顺序与宽度排列；跳过不可读字段；保留视图宽度作为缺省', () => {
    const r = layoutColumns(all, base, [{ field: 'stage', width: 80 }, { field: 'secret' }, { field: 'name' }])
    expect(r.columns.map((c) => c.name)).toEqual(['stage', 'name'])
    expect(r.widths).toEqual({ name: 120, stage: 80 })
  })
})
