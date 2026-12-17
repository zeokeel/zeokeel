import { describe, expect, it } from 'vitest'
import {
  COMPOSITION,
  compositionErrors,
  compositionOf,
  createLines,
  linesFromRecord,
  lockLines,
  serverPath,
  updateLines,
  withCompositions,
} from './composition.ts'
import type { UiManifest } from './manifest.ts'
import type { ObjectSchema } from './schema.ts'

const lineSchema: ObjectSchema = {
  type: 'object',
  required: ['request', 'product', 'quantity'],
  properties: {
    request: {
      type: 'string',
      format: 'uuid',
      title: '采购申请',
      'x-zeokeel-ref': { object: 'purchase_request' },
      'x-zeokeel-access': 'write',
    },
    product: {
      type: 'string',
      format: 'uuid',
      title: '产品',
      'x-zeokeel-ref': { object: 'product' },
      'x-zeokeel-access': 'write',
    },
    unit_price: {
      type: 'string',
      title: '单价',
      'x-zeokeel-type': 'money',
      'x-zeokeel-lookup': { ref: 'product', field: 'list_price' },
      'x-zeokeel-access': 'write',
    },
    tax_rate: {
      type: 'number',
      title: '税率',
      'x-zeokeel-lookup': { ref: 'product', field: 'tax_rate', editable: false },
      'x-zeokeel-access': 'write',
    },
    quantity: { type: 'number', title: '数量', 'x-zeokeel-access': 'write' },
    subtotal: {
      type: 'string',
      title: '小计',
      'x-zeokeel-type': 'money',
      'x-zeokeel-formula': 'self.quantity',
      'x-zeokeel-access': 'write',
    },
    cost: { type: 'string', title: '成本', 'x-zeokeel-type': 'money', 'x-zeokeel-access': 'none' },
    note: { type: 'string', title: '备注', 'x-zeokeel-access': 'read' },
  },
}

const manifest = (): UiManifest => ({
  objects: {
    purchase_request: {
      schema: {
        type: 'object',
        properties: {
          title: { type: 'string', title: '标题', 'x-zeokeel-access': 'write' },
          total: {
            type: 'string',
            'x-zeokeel-type': 'money',
            'x-zeokeel-rollup': { relation: 'lines', aggregate: 'sum', field: 'subtotal' },
          },
        },
      },
      compositions: [
        {
          name: 'lines',
          object: 'request_line',
          fk: 'request',
          title: '申请明细',
          minItems: 1,
          maxItems: 3,
          editable: true,
          orderBy: ['line_no'],
        },
      ],
    },
    request_line: { title: '申请明细行', titleField: 'product', schema: lineSchema },
    product: {
      schema: {
        type: 'object',
        properties: {
          list_price: { type: 'string', 'x-zeokeel-type': 'money', 'x-zeokeel-access': 'write' },
          tax_rate: { type: 'number', 'x-zeokeel-access': 'none' },
        },
      },
    },
  },
})

describe('withCompositions：组成关系注入单据 schema（第 12.3.3 节）', () => {
  const m = withCompositions(manifest(), { lookupLater: '保存后带出' })
  const parent = m.objects.purchase_request?.schema as ObjectSchema
  const lines = parent.properties?.lines

  it('单据 schema 增加明细数组属性，带 x-zeokeel-composition 标记；不修改输入', () => {
    expect(lines?.type).toBe('array')
    expect(lines?.title).toBe('申请明细')
    expect(compositionOf(lines)).toMatchObject({
      name: 'lines',
      object: 'request_line',
      fk: 'request',
      minItems: 1,
      maxItems: 3,
      editable: true,
      titleField: 'product',
    })
    expect(manifest().objects.purchase_request?.schema.properties?.lines).toBeUndefined()
    expect(withCompositions(m, { lookupLater: 'x' })).toBe(m)
  })

  it('明细字段：去掉外键与不可读字段，只读访问与不可改的带值字段标 readOnly，required 同步', () => {
    const items = lines?.items as ObjectSchema
    expect(Object.keys(items.properties ?? {})).toEqual([
      'product',
      'unit_price',
      'tax_rate',
      'quantity',
      'subtotal',
      'note',
    ])
    expect(items.required).toEqual(['product', 'quantity'])
    expect(items.properties?.note?.readOnly).toBe(true)
    expect(items.properties?.tax_rate?.readOnly).toBe(true)
    expect(items.properties?.unit_price?.readOnly).toBeUndefined()
  })

  it('合计列：被单据汇总 sum 的字段与金额字段', () => {
    expect(compositionOf(lines)?.totals).toEqual(['subtotal'])
  })

  it('带值来源字段不可读时提示 "保存后带出"', () => {
    const items = lines?.items as ObjectSchema
    expect(items.properties?.tax_rate?.['x-zeokeel-ui']).toEqual({ placeholder: '保存后带出' })
    expect(items.properties?.unit_price?.['x-zeokeel-ui']).toBeUndefined()
  })

  it('明细对象不可读（manifest 中没有）时不注入', () => {
    const src = manifest()
    delete src.objects.request_line
    expect(
      withCompositions(src, { lookupLater: '' }).objects.purchase_request?.schema.properties?.lines,
    ).toBeUndefined()
  })

  it('明细不出现在列表、详情字段中（fieldsOf 跳过）', async () => {
    const { fieldsOf } = await import('./schema.ts')
    expect(fieldsOf(parent).map((f) => f.name)).toEqual(['title', 'total'])
  })
})

const itemSchema = (withCompositions(manifest(), { lookupLater: '' }).objects.purchase_request?.schema.properties?.lines
  ?.items ?? { type: 'object' }) as ObjectSchema

describe('明细的表单数据与提交（第 10.4.3 节组成写）', () => {
  it('linesFromRecord：记录中的明细 → 表单行（保留 id、row_version），关联显示名按 "<关系>.<字段>" 汇总', () => {
    const { rows, labels } = linesFromRecord('lines', itemSchema, [
      { id: 'l1', row_version: 2, request: 'r1', product: { id: 'p1', title: '螺丝' }, quantity: 3, created_at: 'x' },
      { id: 'l2', row_version: 1, request: 'r1', product: { id: 'p2', title: '螺母' }, quantity: 1 },
    ])
    expect(rows).toEqual([
      { id: 'l1', row_version: 2, product: 'p1', quantity: 3 },
      { id: 'l2', row_version: 1, product: 'p2', quantity: 1 },
    ])
    expect(labels).toEqual({
      'lines.product': [
        { value: 'p1', label: '螺丝' },
        { value: 'p2', label: '螺母' },
      ],
    })
  })

  it('createLines：每行只含可写、非只读字段，省略空值与界面用的行键', () => {
    expect(
      createLines(itemSchema, [
        { _key: 'k1', product: 'p1', quantity: 2, subtotal: '9', note: 'x', unit_price: '' },
        { _key: 'k2', product: 'p2' },
      ]),
    ).toEqual([{ product: 'p1', quantity: 2 }, { product: 'p2' }])
  })

  it('updateLines：新增行无 id；修改行带 id、row_version 且只含变化字段；删除行 _delete；行号映射', () => {
    const original = [
      { id: 'l1', row_version: 2, product: 'p1', quantity: 3 },
      { id: 'l2', row_version: 1, product: 'p2', quantity: 1 },
      { id: 'l3', row_version: 5, product: 'p3', quantity: 1 },
    ]
    const current = [
      { id: 'l1', row_version: 2, product: 'p1', quantity: 3 },
      { _key: 'n1', product: 'p9', quantity: 7 },
      { id: 'l3', row_version: 5, product: 'p3', quantity: undefined },
    ]
    const r = updateLines(itemSchema, original, current)
    expect(r.items).toEqual([
      { product: 'p9', quantity: 7 },
      { id: 'l3', row_version: 5, quantity: null },
      { id: 'l2', row_version: 1, _delete: true },
    ])
    expect(r.rowOf).toEqual([1, 2, -1])
  })

  it('updateLines：没有变化时 items 为空', () => {
    const original = [{ id: 'l1', row_version: 2, product: 'p1', quantity: 3 }]
    expect(updateLines(itemSchema, original, [...original]).items).toEqual([])
  })
})

describe('serverPath：服务端错误路径 → 表单路径', () => {
  it('lines[3].qty → /lines/3/qty；按请求中的行号映射回表单行', () => {
    expect(serverPath('lines[3].quantity')).toBe('/lines/3/quantity')
    expect(serverPath('.lines[1].quantity', { lines: [4, 0] })).toBe('/lines/0/quantity')
    expect(serverPath('lines[0].quantity', { lines: [-1] })).toBe('/lines')
    expect(serverPath('customer.name')).toBe('/customer/name')
    expect(serverPath('lines')).toBe('/lines')
  })
})

describe('compositionErrors：行数限制（第 12.3.3 节）', () => {
  const parent = withCompositions(manifest(), { lookupLater: '' }).objects.purchase_request?.schema as ObjectSchema
  const t = (k: string, o?: Record<string, unknown>) => `${k}:${JSON.stringify(o ?? {})}`

  it('少于 minItems、多于 maxItems 时在明细上报错', () => {
    expect(compositionErrors(parent, { lines: [] }, t).map((e) => [e.instancePath, e.message])).toEqual([
      ['/lines', 'lines.minItems:{"count":1}'],
    ])
    expect(compositionErrors(parent, { lines: [{}, {}, {}, {}] }, t).map((e) => e.message)).toEqual([
      'lines.maxItems:{"count":3}',
    ])
    expect(compositionErrors(parent, { lines: [{}] }, t)).toEqual([])
  })

  it('没有组成关系时为空', () => {
    expect(compositionErrors(lineSchema, {}, t)).toEqual([])
  })
})

it('COMPOSITION 常量', () => {
  expect(COMPOSITION).toBe('x-zeokeel-composition')
})

describe('lockLines：明细可编辑条件按已保存的单据求值', async () => {
  const { createCel } = await import('@zeokeel/cel')
  const env = { cel: createCel({ timeZone: 'UTC' }), user: { id: 'u', roles: [], departments: [] }, timeZone: 'UTC' }
  const src = manifest()
  const comp = src.objects.purchase_request?.compositions?.[0]
  if (comp) comp.editableWhen = "self.state == 'draft'"
  const parent = withCompositions(src, { lookupLater: '' }).objects.purchase_request?.schema as ObjectSchema

  it('条件为假时只读，为真时不变', () => {
    expect(lockLines(parent, { state: 'approved' }, env).properties?.lines?.readOnly).toBe(true)
    expect(lockLines(parent, { state: 'draft' }, env)).toBe(parent)
  })

  it('条件求值出错时不锁定（以保存时为准）', () => {
    expect(lockLines(parent, {}, env)).toBe(parent)
  })
})

describe('注入的明细字段的访问级别（ADR-238）', () => {
  it('明细字段由前端注入、后端不标注：显式为 write（可否编辑另由 editable / editableWhen 决定）', () => {
    const parent = withCompositions(manifest(), { lookupLater: '' }).objects.purchase_request?.schema as ObjectSchema
    expect(parent.properties?.lines?.['x-zeokeel-access']).toBe('write')
  })
})
