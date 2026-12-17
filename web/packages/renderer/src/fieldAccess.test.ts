import { describe, expect, it } from 'vitest'
import { fieldAccess, fieldsOf, type ObjectSchema } from './schema.ts'
import { createArgs } from './submit.ts'
import { createDefaults, formSchema } from './uischema.ts'

// ADR-238：列表、详情、表单、提交共用 fieldAccess；缺少 x-zeokeel-access 时一律按 read（后端总是标注，缺省说明数据不完整）。
const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称', 'x-zeokeel-access': 'write' },
    note: { type: 'string', title: '备注', default: 'x' },
    secret: { type: 'string', 'x-zeokeel-access': 'none' },
  },
}

describe('fieldAccess（ADR-238）', () => {
  it('读取 x-zeokeel-access；缺省为 read；可显式给出缺省值', () => {
    expect(fieldAccess({ type: 'string', 'x-zeokeel-access': 'write' })).toBe('write')
    expect(fieldAccess({ type: 'string' })).toBe('read')
    expect(fieldAccess(undefined)).toBe('read')
    expect(fieldAccess({ type: 'string' }, 'write')).toBe('write')
  })

  it('列表、表单、提交一致：未标注的字段只读、不提交、不预填', () => {
    expect(fieldsOf(schema).find((f) => f.name === 'note')?.access).toBe('read')
    expect(formSchema(schema).properties?.note?.readOnly).toBe(true)
    expect(createArgs(schema, { name: 'a', note: 'b' })).toEqual({ name: 'a' })
    expect(createDefaults(schema)).toEqual({})
  })

  it('设计器预览、公开表单等没有用户上下文的场景显式传入 write', () => {
    expect(formSchema(schema, { defaultAccess: 'write' }).properties?.note?.readOnly).toBeUndefined()
    expect(createArgs(schema, { name: 'a', note: 'b' }, { defaultAccess: 'write' })).toEqual({ name: 'a', note: 'b' })
    expect(createDefaults(schema, { defaultAccess: 'write' })).toEqual({ note: 'x' })
    expect(formSchema(schema, { defaultAccess: 'write' }).properties?.secret).toBeUndefined()
  })
})
