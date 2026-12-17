import { describe, expect, it } from 'vitest'
import { cascadeTarget, cascadeWhere, stillMatching, targetKey } from './cascade.ts'
import type { PickerSource } from './source.tsx'

const ref = { object: 'contact', match: { customer: 'customer' } }

describe('cascadeWhere（级联选择的等值条件，第 5.5.3 节）', () => {
  it('取表单中上游字段的值；上游为空时不筛选', () => {
    expect(cascadeWhere(ref, { customer: 'c1' })).toEqual({ customer: 'c1' })
    expect(cascadeWhere(ref, { customer: '' })).toBeUndefined()
    expect(cascadeWhere(ref, { customer: null })).toBeUndefined()
    expect(cascadeWhere(ref, {})).toBeUndefined()
    expect(cascadeWhere(ref, undefined)).toBeUndefined()
    expect(cascadeWhere({ object: 'contact' }, { customer: 'c1' })).toBeUndefined()
  })
  it('多个条件只保留有值的', () => {
    const r = { object: 'x', match: { customer: 'customer', region: 'area' } }
    expect(cascadeWhere(r, { customer: 'c1', area: '' })).toEqual({ customer: 'c1' })
    expect(cascadeWhere(r, { customer: 'c1', area: '华东' })).toEqual({ customer: 'c1', region: '华东' })
  })
})

describe('cascadeTarget / targetKey', () => {
  it('带上 where；不同条件的键不同，相同条件的键相同', () => {
    const a = cascadeTarget(ref, { customer: 'c1' })
    expect(a).toEqual({ object: 'contact', where: { customer: 'c1' } })
    expect(targetKey(a)).toBe(targetKey(cascadeTarget(ref, { customer: 'c1', other: 1 })))
    expect(targetKey(a)).not.toBe(targetKey(cascadeTarget(ref, { customer: 'c2' })))
    expect(cascadeTarget({ object: 'x', app: 'hr' }, {})).toEqual({ object: 'x', app: 'hr' })
  })
})

describe('stillMatching（上游变化后已选值是否仍匹配）', () => {
  it('按带条件的目标解析已选 ID，返回仍能查到的', async () => {
    const calls: unknown[] = []
    const source: PickerSource = {
      search: async () => [],
      resolve: async (_k, ids, target) => {
        calls.push(target)
        return ids.filter((id) => id === 'p1').map((id) => ({ value: id, label: id }))
      },
      upload: async () => ({ id: '', name: '' }),
    }
    const target = cascadeTarget(ref, { customer: 'c2' })
    expect(await stillMatching(source, target, ['p1', 'p2'])).toEqual(['p1'])
    expect(calls).toEqual([target])
    expect(await stillMatching(source, target, [])).toEqual([])
  })
})
