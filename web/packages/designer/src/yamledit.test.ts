import { describe, expect, it } from 'vitest'
import { parseDocument } from 'yaml'
import { getAt, moveItem, moveKey, renameKey, setAt, uniqueName } from './yamledit.ts'

const doc = () =>
  parseDocument(`spec:
  # 字段
  props:
    a: 1   # 第一个
    b: 2
    c: 3
  list: [x, y, z]
`)

describe('yamledit（基于 Document 的修改，保留注释与顺序）', () => {
  it('setAt 设置值；undefined 删除；对象值转换为节点后可继续深入修改', () => {
    const d = doc()
    setAt(d, ['spec', 'props', 'b'], { k: 1 })
    setAt(d, ['spec', 'props', 'b', 'k'], 2)
    expect(getAt(d, ['spec', 'props', 'b'])).toEqual({ k: 2 })
    setAt(d, ['spec', 'props', 'c'], undefined)
    expect(getAt(d, ['spec', 'props'])).toEqual({ a: 1, b: { k: 2 } })
    expect(d.toString()).toContain('# 第一个')
  })

  it('setAt 修改标量时保留行尾注释', () => {
    const d = doc()
    setAt(d, ['spec', 'props', 'a'], 5)
    expect(d.toString()).toContain('a: 5 # 第一个')
  })

  it('setAt 在不存在的路径上创建中间映射', () => {
    const d = doc()
    setAt(d, ['spec', 'x', 'y'], 'v')
    expect(getAt(d, ['spec', 'x'])).toEqual({ y: 'v' })
  })

  it('setAt 删除不存在的键不报错', () => {
    const d = doc()
    setAt(d, ['spec', 'nope', 'deep'], undefined)
    expect(getAt(d, ['spec', 'nope'])).toBeUndefined()
  })

  it('renameKey 原位改名，保持位置与注释', () => {
    const d = doc()
    renameKey(d, ['spec', 'props'], 'a', 'aa')
    const s = d.toString()
    expect(Object.keys(getAt(d, ['spec', 'props']) as object)).toEqual(['aa', 'b', 'c'])
    expect(s).toContain('aa: 1 # 第一个')
    expect(() => renameKey(d, ['spec', 'props'], 'b', 'c')).toThrow()
  })

  it('moveKey 在映射中移动键', () => {
    const d = doc()
    moveKey(d, ['spec', 'props'], 'c', -2)
    expect(Object.keys(getAt(d, ['spec', 'props']) as object)).toEqual(['c', 'a', 'b'])
    moveKey(d, ['spec', 'props'], 'c', -1) // 越界时不动
    expect(Object.keys(getAt(d, ['spec', 'props']) as object)).toEqual(['c', 'a', 'b'])
  })

  it('moveItem 在序列中移动元素', () => {
    const d = doc()
    moveItem(d, ['spec', 'list'], 0, 2)
    expect(getAt(d, ['spec', 'list'])).toEqual(['y', 'z', 'x'])
  })

  it('uniqueName 生成不冲突的 api_name', () => {
    expect(uniqueName('field', [])).toBe('field')
    expect(uniqueName('field', ['field', 'field_2'])).toBe('field_3')
  })
})
