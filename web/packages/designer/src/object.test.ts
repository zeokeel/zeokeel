import { describe, expect, it } from 'vitest'
import {
  addField,
  allowedConstraints,
  baseSchema,
  enumOptions,
  fieldsOf,
  inferType,
  logicalType,
  moveField,
  newObject,
  removeField,
  renameField,
  setEnumOptions,
  setFieldProp,
  setFieldType,
  setRequired,
  setValidations,
} from './object.ts'
import { editResource, listResources } from './source.ts'

const OBJ = `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: opportunity
  title: 商机
spec:
  titleField: name
  schema:
    type: object
    required: [name, customer]
    properties:
      name:
        type: string
        title: 商机名称   # 显示名
        maxLength: 200
        x-zeokeel-id: fld_a
      customer:
        type: string
        format: uuid
        title: 客户
        x-zeokeel-ref: {object: customer}
      amount:
        type: string
        title: 金额
        x-zeokeel-type: money
        x-zeokeel-scale: 2
      stage:
        type: string
        title: 阶段
        oneOf:
          - {const: lead, title: 线索}
          - {const: won, title: 赢单}
  stateMachine:
    field: stage
    initial: lead
    transitions:
      - {name: win, title: 赢单, from: [lead], to: won, requiredFields: [amount]}
  indexes:
    - fields: [customer, stage]
`

const edit = (fn: Parameters<typeof editResource>[2]) => editResource(OBJ, 0, fn)
const value = (src: string) => listResources(src)[0]?.value as never

describe('逻辑类型推断（第 5.5.4 节推断规则）', () => {
  it.each([
    [{ type: 'string' }, 'text'],
    [{ type: 'string', format: 'date' }, 'date'],
    [{ type: 'string', format: 'date-time' }, 'datetime'],
    [{ type: 'string', format: 'time' }, 'time'],
    [{ type: 'string', format: 'email' }, 'email'],
    [{ type: 'string', format: 'uri' }, 'url'],
    [{ type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'c' } }, 'ref'],
    [{ type: 'string', format: 'uuid' }, undefined],
    [{ type: 'string', oneOf: [{ const: 'a' }] }, 'enum'],
    [{ type: 'string', enum: ['a'] }, 'enum'],
    [{ type: 'integer' }, 'integer'],
    [{ type: 'number' }, 'decimal'],
    [{ type: 'boolean' }, 'boolean'],
    [{ type: 'array' }, undefined],
    [{ type: 'object' }, 'json'],
  ] as const)('%j → %s', (schema, t) => {
    expect(inferType(schema as never)).toBe(t)
  })

  it('显式的 x-zeokeel-type 优先', () => {
    expect(logicalType({ type: 'string', 'x-zeokeel-type': 'money' })).toBe('money')
    expect(logicalType({ type: 'string' })).toBe('text')
  })
})

describe('baseSchema（各逻辑类型的 JSON Schema 关键字，第 5.5.4 节）', () => {
  it.each([
    ['text', { type: 'string' }],
    ['longtext', { type: 'string', 'x-zeokeel-type': 'longtext' }],
    ['money', { type: 'string', 'x-zeokeel-type': 'money', 'x-zeokeel-precision': 18, 'x-zeokeel-scale': 2 }],
    ['decimal', { type: 'string', 'x-zeokeel-type': 'decimal', 'x-zeokeel-precision': 18, 'x-zeokeel-scale': 6 }],
    ['percent', { type: 'number', 'x-zeokeel-type': 'percent', minimum: 0, maximum: 1 }],
    ['date', { type: 'string', format: 'date' }],
    ['user', { type: 'string', format: 'uuid', 'x-zeokeel-type': 'user' }],
    ['multiuser', { type: 'array', 'x-zeokeel-type': 'multiuser', items: { type: 'string', format: 'uuid' } }],
    ['ref', { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: '' } }],
    [
      'multiref',
      {
        type: 'array',
        'x-zeokeel-type': 'multiref',
        items: { type: 'string', format: 'uuid' },
        'x-zeokeel-ref': { object: '' },
      },
    ],
    ['enum', { type: 'string', oneOf: [{ const: 'option1', title: '选项 1' }] }],
    [
      'multienum',
      {
        type: 'array',
        'x-zeokeel-type': 'multienum',
        items: { type: 'string', oneOf: [{ const: 'option1', title: '选项 1' }] },
      },
    ],
    [
      'autonumber',
      { type: 'string', readOnly: true, 'x-zeokeel-type': 'autonumber', 'x-zeokeel-autonumber': { format: '{seq:6}' } },
    ],
    ['json', { type: 'object' }],
  ] as const)('%s', (t, s) => {
    expect(baseSchema(t)).toEqual(s)
    // 基础 Schema 推出的类型就是它自己
    expect(logicalType(baseSchema(t))).toBe(t)
  })

  it('允许的约束随类型变化', () => {
    expect(allowedConstraints('text')).toContain('maxLength')
    expect(allowedConstraints('integer')).toContain('minimum')
    expect(allowedConstraints('integer')).not.toContain('maxLength')
    expect(allowedConstraints('multienum')).toContain('maxItems')
  })
})

describe('fieldsOf', () => {
  it('按声明顺序列出字段、类型、必填、引用目标', () => {
    const fs = fieldsOf(value(OBJ))
    expect(fs.map((f) => [f.name, f.title, f.type, f.required])).toEqual([
      ['name', '商机名称', 'text', true],
      ['customer', '客户', 'ref', true],
      ['amount', '金额', 'money', false],
      ['stage', '阶段', 'enum', false],
    ])
    expect(fs[1]?.ref).toBe('customer')
    expect(fs[0]?.id).toBe('fld_a')
  })
})

describe('字段编辑（写回 YAML，保留注释）', () => {
  it('addField 追加字段，带类型的基础关键字', () => {
    const out = edit((d) => addField(d, 'close_date', 'date', '成交日期'))
    const f = fieldsOf(value(out)).at(-1)
    expect(f).toMatchObject({ name: 'close_date', title: '成交日期', type: 'date', required: false })
    expect(out).toContain('# 显示名')
  })

  it('addField 拒绝重名与非法名', () => {
    expect(() => edit((d) => addField(d, 'name', 'text', 'x'))).toThrow()
    expect(() => edit((d) => addField(d, 'created_at', 'text', 'x'))).toThrow()
  })

  it('removeField 同时从 required、索引中移除', () => {
    const out = edit((d) => removeField(d, 'customer'))
    const v = value(out) as { spec: { schema: { required: string[] }; indexes: { fields: string[] }[] } }
    expect(v.spec.schema.required).toEqual(['name'])
    expect(v.spec.indexes[0]?.fields).toEqual(['stage'])
  })

  it('renameField 原位改名并更新对象内的引用，稳定 ID 不变', () => {
    const out = edit((d) => renameField(d, 'stage', 'phase'))
    const v = value(out) as {
      spec: {
        schema: { properties: Record<string, unknown> }
        stateMachine: { field: string; transitions: { requiredFields: string[] }[] }
        indexes: { fields: string[] }[]
      }
    }
    expect(Object.keys(v.spec.schema.properties)).toEqual(['name', 'customer', 'amount', 'phase'])
    expect(v.spec.stateMachine.field).toBe('phase')
    expect(v.spec.indexes[0]?.fields).toEqual(['customer', 'phase'])
    const out2 = edit((d) => renameField(d, 'name', 'title2'))
    const v2 = value(out2) as {
      spec: {
        titleField: string
        schema: { required: string[]; properties: Record<string, { 'x-zeokeel-id': string }> }
      }
    }
    expect(v2.spec.titleField).toBe('title2')
    expect(v2.spec.schema.required).toEqual(['title2', 'customer'])
    expect(v2.spec.schema.properties.title2?.['x-zeokeel-id']).toBe('fld_a')
    const out3 = edit((d) => renameField(d, 'amount', 'money_total'))
    expect(out3).toContain('requiredFields: [money_total]')
  })

  it('setFieldType 替换类型关键字，保留 title、稳定 ID 与仍然适用的约束', () => {
    const out = edit((d) => setFieldType(d, 'name', 'longtext'))
    const f = (value(out) as { spec: { schema: { properties: Record<string, Record<string, unknown>> } } }).spec.schema
      .properties.name
    expect(f).toEqual({
      type: 'string',
      title: '商机名称',
      maxLength: 200,
      'x-zeokeel-id': 'fld_a',
      'x-zeokeel-type': 'longtext',
    })
    const out2 = edit((d) => setFieldType(d, 'name', 'integer'))
    const f2 = (value(out2) as { spec: { schema: { properties: Record<string, Record<string, unknown>> } } }).spec
      .schema.properties.name
    expect(f2).toEqual({ type: 'integer', title: '商机名称', 'x-zeokeel-id': 'fld_a' })
  })

  it('setRequired 增删 required 项', () => {
    const out = edit((d) => {
      setRequired(d, 'amount', true)
      setRequired(d, 'name', false)
    })
    expect((value(out) as { spec: { schema: { required: string[] } } }).spec.schema.required).toEqual([
      'customer',
      'amount',
    ])
  })

  it('setRequired 去掉最后一项时删除 required 键', () => {
    const out = edit((d) => {
      setRequired(d, 'name', false)
      setRequired(d, 'customer', false)
    })
    expect(out).not.toContain('required:')
  })

  it('setFieldProp 设置与删除关键字', () => {
    const out = edit((d) => {
      setFieldProp(d, 'name', 'minLength', 2)
      setFieldProp(d, 'name', 'maxLength', undefined)
      setFieldProp(d, 'customer', 'x-zeokeel-ref', { object: 'account', onDelete: 'cascade' })
    })
    const v = value(out) as { spec: { schema: { properties: Record<string, Record<string, unknown>> } } }
    expect(v.spec.schema.properties.name).toMatchObject({ minLength: 2 })
    expect(v.spec.schema.properties.name).not.toHaveProperty('maxLength')
    expect(v.spec.schema.properties.customer?.['x-zeokeel-ref']).toEqual({ object: 'account', onDelete: 'cascade' })
  })

  it('moveField 调整字段顺序', () => {
    const out = edit((d) => moveField(d, 'stage', -3))
    expect(fieldsOf(value(out)).map((f) => f.name)).toEqual(['stage', 'name', 'customer', 'amount'])
  })

  it('枚举选项读写（oneOf 形式）', () => {
    const v = value(OBJ) as { spec: { schema: { properties: Record<string, never> } } }
    expect(enumOptions(v.spec.schema.properties.stage)).toEqual([
      { value: 'lead', title: '线索' },
      { value: 'won', title: '赢单' },
    ])
    expect(enumOptions({ type: 'string', enum: ['a', 'b'] })).toEqual([
      { value: 'a', title: 'a' },
      { value: 'b', title: 'b' },
    ])
    const out = edit((d) =>
      setEnumOptions(
        d,
        ['spec', 'schema', 'properties', 'stage'],
        [
          { value: 'lead', title: '线索' },
          { value: 'lost', title: '输单' },
        ],
      ),
    )
    expect(out).toContain('- {const: lost, title: 输单}')
  })

  it('setValidations 写入对象级规则；空列表删除键', () => {
    const out = edit((d) =>
      setValidations(d, ['spec', 'schema'], [{ rule: 'size(self.name) > 1', message: '名称太短', fieldPath: '.name' }]),
    )
    expect(out).toContain('x-zeokeel-validations:')
    expect(out).toContain('rule: size(self.name) > 1')
    const out2 = editResource(out, 0, (d) => setValidations(d, ['spec', 'schema'], []))
    expect(out2).not.toContain('x-zeokeel-validations')
  })
})

describe('newObject', () => {
  it('生成带一个名称字段的对象资源', () => {
    const r = newObject('paas.example.com/v1', 'contract', '合同')
    expect(r).toMatchObject({
      kind: 'Object',
      metadata: { name: 'contract', title: '合同' },
      spec: { titleField: 'name', schema: { type: 'object', required: ['name'] } },
    })
  })
})
