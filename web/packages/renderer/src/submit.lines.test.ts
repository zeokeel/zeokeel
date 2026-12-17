// 组成明细（ADR-060）在表单数据、提交参数与错误映射中的处理（第 10.4.3 节、第 12.3.4 节）。
import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { COMPOSITION } from './composition.ts'
import type { ObjectSchema } from './schema.ts'
import { classifySubmitError, createArgs, toFormData, updateArgs } from './submit.ts'
import { createDefaults, defaultUiSchema, formSchema } from './uischema.ts'

const items: ObjectSchema = {
  type: 'object',
  required: ['product'],
  properties: {
    product: { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'product' }, 'x-zeokeel-access': 'write' },
    quantity: { type: 'number', 'x-zeokeel-access': 'write' },
  },
}
const meta = { name: 'lines', object: 'line', fk: 'request', minItems: 1, maxItems: 10, editable: false, totals: [] }
const schema: ObjectSchema = {
  type: 'object',
  properties: {
    title: { type: 'string', 'x-zeokeel-access': 'write' },
    lines: { type: 'array', items: items as never, [COMPOSITION]: meta, 'x-zeokeel-access': 'write' },
  },
}

describe('表单数据', () => {
  it('toFormData：明细（expand 结果）转为表单行，显示名按 "<关系>.<字段>"', () => {
    const { data, labels } = toFormData(schema, {
      id: 'r1',
      row_version: 1,
      title: 'a',
      lines: [{ id: 'l1', row_version: 1, request: 'r1', product: { id: 'p1', title: '螺丝' }, quantity: 2 }],
    })
    expect(data.lines).toEqual([{ id: 'l1', row_version: 1, product: 'p1', quantity: 2 }])
    expect(labels['lines.product']).toEqual([{ value: 'p1', label: '螺丝' }])
  })

  it('createDefaults：明细初始为空数组', () => {
    expect(createDefaults(schema)).toEqual({ lines: [] })
  })

  it('formSchema：编辑时无权编辑明细则明细只读；新建时可写', () => {
    expect(formSchema(schema, { mode: 'edit' }).properties?.lines?.readOnly).toBe(true)
    expect(formSchema(schema, { mode: 'create' }).properties?.lines?.readOnly).toBeUndefined()
  })

  it('defaultUiSchema：明细子表放在最后', () => {
    const s: ObjectSchema = {
      ...schema,
      properties: { lines: schema.properties?.lines ?? {}, title: { type: 'string' } },
    }
    expect(defaultUiSchema(s)).toEqual({
      type: 'VerticalLayout',
      elements: [
        { type: 'Control', scope: '#/properties/title' },
        { type: 'Control', scope: '#/properties/lines' },
      ],
    })
  })
})

describe('提交参数', () => {
  it('createArgs：带出完整明细数组', () => {
    expect(createArgs(schema, { title: 'a', lines: [{ _key: 'k', product: 'p1', quantity: 2 }] })).toEqual({
      title: 'a',
      lines: [{ product: 'p1', quantity: 2 }],
    })
  })

  it('updateArgs：明细为补丁；没有变化时不带明细', () => {
    const original = { id: 'r1', row_version: 1, title: 'a', lines: [{ id: 'l1', row_version: 1, product: 'p1' }] }
    expect(updateArgs(schema, original, { ...original })).toEqual({ id: 'r1', row_version: 1 })
    expect(updateArgs(schema, original, { ...original, lines: [{ _key: 'n', product: 'p2' }] })).toEqual({
      id: 'r1',
      row_version: 1,
      lines: [{ product: 'p2' }, { id: 'l1', row_version: 1, _delete: true }],
    })
  })

  it('classifySubmitError：lines[i].字段 按最近一次提交的补丁映射回表单行', () => {
    const original = {
      id: 'r1',
      row_version: 1,
      lines: [
        { id: 'l1', row_version: 1, product: 'p1' },
        { id: 'l2', row_version: 1, product: 'p2' },
      ],
    }
    // 只改了第 2 行：补丁中它是第 0 项
    updateArgs(schema, original, {
      ...original,
      lines: [original.lines[0], { id: 'l2', row_version: 1, product: 'p3' }],
    })
    const e = new ApiError(422, {
      code: 'validation_failed',
      message: '明细有误',
      retryable: false,
      fieldErrors: [{ field: 'lines[0].product', reason: 'FieldValueInvalid', message: '该产品已停售' }],
    })
    const r = classifySubmitError(e)
    expect(r.kind === 'validation' && r.errors.map((x) => x.instancePath)).toEqual(['/lines/1/product'])
  })
})

describe('prepareUiSchema：Form 没有放明细子表时追加在最后', async () => {
  const { createCel } = await import('@zeokeel/cel')
  const { prepareUiSchema } = await import('./uischema.ts')
  const ctx = {
    cel: createCel({ timeZone: 'UTC' }),
    user: { id: 'u', roles: [], departments: [] },
    types: {},
    now: () => new Date(),
  }
  it('追加', () => {
    const ui = prepareUiSchema(
      { type: 'VerticalLayout', elements: [{ type: 'Control', scope: '#/properties/title' }] },
      schema,
      ctx,
    )
    expect(ui.elements).toEqual([
      { type: 'Control', scope: '#/properties/title' },
      { type: 'Control', scope: '#/properties/lines' },
    ])
  })
  it('已放在分组中时不重复', () => {
    const src = {
      type: 'VerticalLayout',
      elements: [{ type: 'Group', label: '明细', elements: [{ type: 'Control', scope: '#/properties/lines' }] }],
    }
    expect(prepareUiSchema(src, schema, ctx)).toEqual(src)
  })
})
