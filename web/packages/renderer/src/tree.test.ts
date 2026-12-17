import { describe, expect, it } from 'vitest'
import {
  autoExpand,
  childCountArgs,
  childCounts,
  levelQuery,
  type TreeRowRef,
  treeKeyAction,
  visibleTreeRows,
} from './tree.ts'

const spec = { parentField: 'parent', titleField: 'name', orderBy: 'sort_no', expandDepth: 1 }

describe('levelQuery', () => {
  it('根层：上级为空；排序按 orderBy 再按标题', () => {
    const q = levelQuery(spec, undefined, { field: 'active', op: 'eq', value: true }, ['name', 'code'])
    expect(q.filter).toEqual({
      and: [
        { field: 'active', op: 'eq', value: true },
        { field: 'parent', op: 'is_null' },
      ],
    })
    expect(q.sort).toEqual([
      { field: 'sort_no', dir: 'asc' },
      { field: 'name', dir: 'asc' },
    ])
    expect(q.fields).toEqual(['name', 'code', 'parent', 'sort_no'])
    expect(q.limit).toBe(200)
  })
  it('子层：上级等于节点 id', () => {
    const q = levelQuery({ parentField: 'parent' }, 'n1', undefined, ['name'])
    expect(q.filter).toEqual({ field: 'parent', op: 'eq', value: 'n1' })
  })
})

describe('子节点数', () => {
  it('一次 aggregate 按上级分组计数', () => {
    expect(childCountArgs('parent', ['a', 'b'])).toEqual({
      groupBy: ['parent'],
      filter: { field: 'parent', op: 'in', value: ['a', 'b'] },
      metrics: [{ fn: 'count', as: 'n' }],
      limit: 2,
    })
  })
  it('分组值可以是 id 或 {id, title}', () => {
    const m = childCounts(
      [
        { parent: 'a', n: 2 },
        { parent: { id: 'b', title: 'B' }, n: '3' },
      ],
      'parent',
    )
    expect(m.get('a')).toBe(2)
    expect(m.get('b')).toBe(3)
  })
})

describe('visibleTreeRows', () => {
  const levels = new Map<string | undefined, TreeRowRef[]>([
    [undefined, [{ id: 'a' }, { id: 'b' }]],
    ['a', [{ id: 'a1' }, { id: 'a2' }]],
    ['a1', [{ id: 'a11' }]],
  ])
  const counts = new Map([
    ['a', 2],
    ['a1', 1],
    ['b', 0],
  ])
  it('展开的节点列出已加载的子节点；未加载时显示加载中占位', () => {
    const rows = visibleTreeRows(levels, counts, new Set(['a', 'b']))
    expect(rows.map((r) => [r.kind, r.id, r.depth])).toEqual([
      ['node', 'a', 0],
      ['node', 'a1', 1],
      ['node', 'a2', 1],
      ['node', 'b', 0],
    ])
    expect(rows[0]).toMatchObject({ expandable: true, expanded: true, posInSet: 1, setSize: 2 })
    expect(rows[1]).toMatchObject({ expandable: true, expanded: false })
    expect(rows[3]).toMatchObject({ expandable: false })
  })
  it('还有更多的层在末尾有 "加载更多" 行', () => {
    const rows = visibleTreeRows(levels, counts, new Set(['a']), new Set<string | undefined>([undefined, 'a']))
    expect(rows.map((r) => `${r.kind}:${r.id}`)).toEqual([
      'node:a',
      'node:a1',
      'node:a2',
      'more:a:more',
      'node:b',
      'more::more',
    ])
  })
  it('子层尚未加载时有加载中行', () => {
    const rows = visibleTreeRows(new Map([[undefined, [{ id: 'a' }]]]), new Map([['a', 3]]), new Set(['a']))
    expect(rows.map((r) => r.kind)).toEqual(['node', 'loading'])
  })
})

describe('autoExpand', () => {
  it('按 expandDepth 自动展开有子节点的节点', () => {
    const counts = new Map([
      ['a', 2],
      ['b', 0],
    ])
    expect([...autoExpand(['a', 'b'], counts, 0, 1)]).toEqual(['a'])
    expect([...autoExpand(['a', 'b'], counts, 1, 1)]).toEqual([])
    expect([...autoExpand(['a'], counts, 0, 0)]).toEqual([])
  })
})

describe('treeKeyAction', () => {
  const row = { id: 'a', expandable: true, expanded: false, depth: 0 }
  it('右箭头展开、左箭头折叠或回到上级、上下移动', () => {
    expect(treeKeyAction('ArrowRight', row)).toBe('expand')
    expect(treeKeyAction('ArrowRight', { ...row, expanded: true })).toBe('first-child')
    expect(treeKeyAction('ArrowLeft', { ...row, expanded: true })).toBe('collapse')
    expect(treeKeyAction('ArrowLeft', { ...row, depth: 1 })).toBe('parent')
    expect(treeKeyAction('ArrowDown', row)).toBe('next')
    expect(treeKeyAction('ArrowUp', row)).toBe('prev')
    expect(treeKeyAction('Enter', row)).toBe('open')
    expect(treeKeyAction('x', row)).toBeUndefined()
  })
})
