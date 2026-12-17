import { describe, expect, it } from 'vitest'
import { type ChangeItem, groupChanges, toggleChange } from './changeList.ts'

const item = (
  id: string,
  kind: string,
  requires: string[] = [],
  change: ChangeItem['change'] = 'added',
): ChangeItem => ({
  id,
  kind,
  name: id,
  title: id,
  change,
  requires,
})

// 视图 v 依赖对象 o；流转所在对象 o2 依赖审批 a；角色 r 依赖 o 与 o2
const items = [
  item('o', 'Object'),
  item('a', 'Approval'),
  item('o2', 'Object', ['a']),
  item('v', 'View', ['o']),
  item('r', 'Role', ['o', 'o2']),
  item('app', 'Application', [], 'modified'),
]

describe('toggleChange：依赖自动勾选 / 取消（第 14.3.3 节）', () => {
  it('勾选一项时连带勾选其依赖（传递）', () => {
    const r = toggleChange(items, new Set(), 'r', true)
    expect([...r.selected].sort()).toEqual(['a', 'o', 'o2', 'r'])
    expect([...r.autoChanged].sort()).toEqual(['a', 'o', 'o2'])
  })
  it('已勾选的依赖不计入 autoChanged', () => {
    const r = toggleChange(items, new Set(['o']), 'v', true)
    expect([...r.selected].sort()).toEqual(['o', 'v'])
    expect(r.autoChanged.size).toBe(0)
  })
  it('取消一项时连带取消依赖它的项（传递）', () => {
    const all = new Set(items.map((i) => i.id))
    const r = toggleChange(items, all, 'a', false)
    expect(r.selected.has('a')).toBe(false)
    expect(r.selected.has('o2')).toBe(false)
    expect(r.selected.has('r')).toBe(false)
    expect(r.selected.has('o')).toBe(true)
    expect([...r.autoChanged].sort()).toEqual(['o2', 'r'])
  })
  it('依赖环不死循环', () => {
    const cyc = [item('x', 'Object', ['y']), item('y', 'Object', ['x'])]
    expect([...toggleChange(cyc, new Set(), 'x', true).selected].sort()).toEqual(['x', 'y'])
    expect(toggleChange(cyc, new Set(['x', 'y']), 'y', false).selected.size).toBe(0)
  })
  it('引用不存在的依赖被忽略', () => {
    const r = toggleChange([item('x', 'View', ['ghost'])], new Set(), 'x', true)
    expect([...r.selected]).toEqual(['x'])
  })
  it('不修改输入集合', () => {
    const before = new Set(['o'])
    toggleChange(items, before, 'v', true)
    expect([...before]).toEqual(['o'])
  })
})

describe('groupChanges：按 数据模型 / 权限 / 流程 / 界面 / 设置 / 集成 分组', () => {
  it('按 kind 归组并保持组顺序', () => {
    const g = groupChanges([...items, item('p', 'Prompt'), item('w', 'Workflow'), item('n', 'Navigation')])
    expect(g.map((x) => x.group)).toEqual(['model', 'permission', 'flow', 'ui', 'settings', 'integration'])
    expect(g.find((x) => x.group === 'flow')?.items.map((i) => i.id)).toEqual(['a', 'w'])
  })
  it('显式给出的 group 优先', () => {
    expect(groupChanges([{ ...item('z', 'Object'), group: 'ui' }])[0]?.group).toBe('ui')
  })
})
