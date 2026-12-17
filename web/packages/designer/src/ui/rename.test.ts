import { describe, expect, it } from 'vitest'
import { editResource, listResources } from '../source.ts'
import { renameFieldVia } from './rename.ts'

const SRC = `kind: Object
metadata: {name: deal, title: 商机}
spec: {schema: {type: object, properties: {amount: {type: number}}}}
---
kind: View
metadata: {name: v, title: 视图}
spec: {object: deal, type: table, table: {columns: [amount]}}
`

describe('renameFieldVia（字段改名的入口）', () => {
  it('有 editSource 时改整份源文本（同步其他资源的引用）', () => {
    let text = SRC
    const ok = renameFieldVia(
      {
        edit: () => false,
        editSource: (fn) => {
          text = fn(text)
          return true
        },
      },
      'deal',
      'amount',
      'total',
    )
    expect(ok).toBe(true)
    expect(((listResources(text)[1]?.value ?? {}) as { spec: { table: unknown } }).spec.table).toEqual({
      columns: ['total'],
    })
  })

  it('没有 editSource 时只改对象自身', () => {
    let text = SRC
    renameFieldVia(
      {
        edit: (fn) => {
          text = editResource(text, 0, fn)
          return true
        },
      },
      'deal',
      'amount',
      'total',
    )
    expect(text).toContain('total: {type: number}')
    expect(text).toContain('columns: [amount]')
  })

  it('改名后报告需要手动确认的位置', () => {
    let text = `${SRC}---
kind: Role
metadata: {name: r, title: R}
spec: {permissions: [{objects: ['*'], actions: [read], when: "self.amount > 0"}]}
`
    let found: unknown[] = []
    renameFieldVia(
      {
        edit: () => false,
        editSource: (fn) => {
          text = fn(text)
          return true
        },
      },
      'deal',
      'amount',
      'total',
      (refs) => {
        found = refs
      },
    )
    expect(found).toMatchObject([{ resource: 'Role/r', path: '/spec/permissions/0/when' }])
  })
})
