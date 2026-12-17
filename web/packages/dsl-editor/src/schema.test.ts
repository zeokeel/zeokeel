import { describe, expect, it } from 'vitest'
import { combinedDslSchema, toMarkers } from './schema.ts'

describe('combinedDslSchema', () => {
  const kinds = {
    Object: { type: 'object', properties: { spec: { type: 'object' } } },
    View: { type: 'object', properties: { spec: { type: 'object', required: ['object'] } } },
  }

  it('按 kind 分派到对应 schema', () => {
    const s = combinedDslSchema(kinds)
    expect(s.type).toBe('object')
    expect(s.required).toEqual(['apiVersion', 'kind', 'metadata'])
    expect(s.properties.kind).toEqual({ enum: ['Object', 'View'] })
    expect(s.allOf).toEqual([
      { if: { properties: { kind: { const: 'Object' } }, required: ['kind'] }, then: kinds.Object },
      { if: { properties: { kind: { const: 'View' } }, required: ['kind'] }, then: kinds.View },
    ])
  })

  it('没有 kind 时 kind 枚举为空', () => {
    expect(combinedDslSchema({}).properties.kind).toEqual({ enum: [] })
  })
})

describe('toMarkers', () => {
  it('把 draft.validate 的错误转换为 Monaco 标记（行号从 1 开始）', () => {
    expect(
      toMarkers([
        { line: 3, column: 5, message: '字段不存在' },
        { message: '缺少 kind' },
        { line: 0, column: 0, message: '非法位置' },
      ]),
    ).toEqual([
      { startLineNumber: 3, startColumn: 5, endLineNumber: 3, endColumn: 1000, message: '字段不存在', severity: 8 },
      { startLineNumber: 1, startColumn: 1, endLineNumber: 1, endColumn: 1000, message: '缺少 kind', severity: 8 },
      { startLineNumber: 1, startColumn: 1, endLineNumber: 1, endColumn: 1000, message: '非法位置', severity: 8 },
    ])
  })
})
