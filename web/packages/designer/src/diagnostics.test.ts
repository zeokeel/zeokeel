import { describe, expect, it } from 'vitest'
import { atPointer, diagnosticsOf, localizeDiagnostics, pointer, summarize } from './diagnostics.ts'

const SRC = `# 头部注释
kind: Object
metadata: {name: a, title: A}
spec: {}
---
kind: View
metadata:
  name: v
  title: V
spec:
  object: nope
`

describe('诊断定位（draft.validate / draft.save 返回的 diagnostics）', () => {
  it('按 kind + name 归属资源，行号换算为资源内行号', () => {
    const ds = localizeDiagnostics(SRC, [
      {
        severity: 'error',
        step: 5,
        code: 'ref',
        doc: 1,
        kind: 'View',
        name: 'v',
        path: '/spec/object',
        line: 11,
        column: 11,
        message: '对象 nope 不存在',
      },
      { severity: 'warning', step: 7, code: 'sm', doc: 0, path: '/spec', line: 4, message: '警告' },
      { severity: 'error', step: 1, code: 'syntax', doc: -1, path: '', message: '全局错误' },
    ])
    expect(ds[0]).toMatchObject({ resource: 'View/v', localLine: 6, column: 11 })
    // 没有 kind / name 时按文档序号（第 n 个非空文档）归属；资源正文含头部注释行
    expect(ds[1]).toMatchObject({ resource: 'Object/a', localLine: 4 })
    expect(ds[2]?.resource).toBeUndefined()
  })

  it('diagnosticsOf 取一个资源的诊断，转换为编辑器标记需要的行列', () => {
    const ds = localizeDiagnostics(SRC, [
      {
        severity: 'error',
        step: 5,
        code: 'ref',
        doc: 1,
        kind: 'View',
        name: 'v',
        path: '/spec/object',
        line: 11,
        message: 'x',
      },
    ])
    expect(diagnosticsOf(ds, 'View', 'v')).toEqual([{ line: 6, message: 'x' }])
    expect(diagnosticsOf(ds, 'Object', 'a')).toEqual([])
  })

  it('pointer / atPointer：按 JSON Pointer 前缀筛选（字段级错误显示在字段旁）', () => {
    expect(pointer(['spec', 'schema', 'properties', 'a/b', 0])).toBe('/spec/schema/properties/a~1b/0')
    const ds = localizeDiagnostics(SRC, [
      {
        severity: 'error',
        step: 3,
        code: 'c',
        doc: 0,
        kind: 'Object',
        name: 'a',
        path: '/spec/schema/properties/x/maxLength',
        message: 'm1',
      },
      {
        severity: 'error',
        step: 3,
        code: 'c',
        doc: 0,
        kind: 'Object',
        name: 'a',
        path: '/spec/schema/properties/xy',
        message: 'm2',
      },
    ])
    expect(atPointer(ds, 'Object', 'a', ['spec', 'schema', 'properties', 'x']).map((d) => d.message)).toEqual(['m1'])
  })

  it('summarize 统计错误与警告', () => {
    expect(
      summarize([
        { severity: 'error', message: '' },
        { severity: 'warning', message: '' },
        { severity: 'error', message: '' },
      ] as never),
    ).toEqual({ errors: 2, warnings: 1 })
  })
})
