import { createAjv } from '@zeokeel/jsonforms-antd'
import type { ErrorObject } from 'ajv'
import { describe, expect, it } from 'vitest'
import { formBlockers, formSetup } from './index.ts'
import type { ObjectSchema } from './schema.ts'

const raw: ObjectSchema = {
  type: 'object',
  required: ['title', 'priority', 'status'],
  properties: {
    title: { type: 'string', maxLength: 5, 'x-zeokeel-access': 'write' },
    priority: { type: 'string', enum: ['low', 'high'], default: 'low', 'x-zeokeel-access': 'write' },
    status: { type: 'string', enum: ['open', 'done'], default: 'open', 'x-zeokeel-access': 'write' },
    owner: { type: 'string', default: '$me', 'x-zeokeel-access': 'write' },
  },
} as ObjectSchema

describe('formSetup（新建 / 编辑表单的 schema 与初始数据，页面接线）', () => {
  it('新建：有默认值的必填字段不必填，预填常量默认值；状态机字段不在表单中', () => {
    const s = formSetup(raw, { stateMachineField: 'status' })
    expect(s.mode).toBe('create')
    expect(s.shape.exclude).toEqual(['status'])
    expect(s.schema.required).toEqual(['title'])
    expect(Object.keys(s.schema.properties ?? {})).not.toContain('status')
    expect(s.initial.data).toEqual({ priority: 'low' })
  })
  it('新建：预填关联字段（从详情页关联区块 "新建" 进入，走查 G8）；不认识的字段忽略', () => {
    const s = formSetup(raw, { stateMachineField: 'status', prefill: { title: 'abc', nope: 'x' } })
    expect(s.initial.data).toEqual({ priority: 'low', title: 'abc' })
    // 编辑时不预填
    expect(formSetup(raw, { record: { id: 'r1', title: 'a' }, prefill: { title: 'b' } }).initial.data.title).toBe('a')
  })
  it('编辑：必填按原样，初始数据取自记录', () => {
    const s = formSetup(raw, { record: { id: 'r1', row_version: 1, title: 'a', priority: 'high' } })
    expect(s.mode).toBe('edit')
    expect(s.schema.required).toEqual(['title', 'priority', 'status'])
    expect(s.initial.data).toMatchObject({ id: 'r1', title: 'a', priority: 'high' })
  })
})

describe('formBlockers（提交前拦截：CEL 规则错误 + JSON Schema 错误）', () => {
  const ajv = createAjv()
  const rule = { instancePath: '/title', keyword: 'x-rule', params: {}, schemaPath: '', message: '规则' } as ErrorObject
  it('ajv 错误也拦截，并且 message 已本地化', () => {
    const { schema } = formSetup(raw, {})
    const errs = formBlockers(ajv, schema, { title: 'abcdef' }, [], (k) => `T:${k}`)
    expect(errs.map((e) => e.message)).toEqual(['T:validation.maxLength'])
    expect(formBlockers(ajv, schema, { title: 'ok' }, [rule], (k) => k)).toEqual([rule])
    expect(formBlockers(ajv, schema, { title: 'ok' }, [], (k) => k)).toEqual([])
  })
})
