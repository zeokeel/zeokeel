import { createI18n } from '@zeokeel/i18n'
import { describe, expect, it } from 'vitest'
import { createAjv } from './ajv.ts'
import { missingRequired, schemaErrors } from './index.ts'

const ajv = createAjv()
const schema = {
  type: 'object',
  required: ['name', 'code'],
  properties: {
    name: { type: 'string', maxLength: 3 },
    code: { type: 'string', pattern: '^[A-Z]+$' },
    qty: { type: 'integer', minimum: 1 },
    note: { type: 'string' },
  },
}

describe('schemaErrors（提交前的 JSON Schema 校验，第 12.3.3 节）', () => {
  it('必填、pattern、长度、范围都报错；required 错误归到缺失字段的 instancePath', () => {
    const errs = schemaErrors(ajv, schema, { name: 'abcd', qty: 0 })
    expect(errs.map((e) => `${e.instancePath}:${e.keyword}`).sort()).toEqual([
      '/code:required',
      '/name:maxLength',
      '/qty:minimum',
    ])
    expect(schemaErrors(ajv, schema, { name: 'ab', code: 'x' }).map((e) => e.keyword)).toEqual(['pattern'])
  })
  it('空值（null、空字符串）等同未填；schema 外的键（id、row_version）不参与校验', () => {
    expect(schemaErrors(ajv, schema, { name: 'ab', code: 'AB', note: null, qty: '', id: 1, row_version: 2 })).toEqual(
      [],
    )
    expect(schemaErrors(ajv, schema, { name: '', code: 'AB' }).map((e) => e.instancePath)).toEqual(['/name'])
  })
  it('给出 t 时 message 为当前语言', async () => {
    const i18n = await createI18n('zh-CN')
    const [e] = schemaErrors(ajv, schema, { name: 'ab' }, (k, o) => i18n.t(k, o))
    expect(e?.message).toBe('必填')
  })
})

describe('missingRequired（未填的必填字段，用于底部操作栏的计数）', () => {
  it('按 schema.required 顺序列出未填字段；null、空字符串等同未填', () => {
    expect(missingRequired(schema, {})).toEqual(['name', 'code'])
    expect(missingRequired(schema, { name: '', code: null })).toEqual(['name', 'code'])
    expect(missingRequired(schema, { name: 'a' })).toEqual(['code'])
    expect(missingRequired(schema, { name: 'a', code: 'B' })).toEqual([])
  })
  it('没有 required 或 required 中的字段不在 properties 里时不计', () => {
    expect(missingRequired({ type: 'object', properties: {} }, {})).toEqual([])
    expect(missingRequired({ type: 'object', required: ['ghost'], properties: {} }, {})).toEqual([])
  })
})
