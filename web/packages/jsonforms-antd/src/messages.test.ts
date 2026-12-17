import { createI18n } from '@zeokeel/i18n'
import type { ErrorObject } from 'ajv'
import { describe, expect, it } from 'vitest'
import { createAjv } from './ajv.ts'
import { ajvMessage } from './messages.ts'

const ajv = createAjv()

function errorsOf(schema: Record<string, unknown>, data: unknown): ErrorObject[] {
  const v = ajv.compile(schema)
  v(data)
  return [...(v.errors ?? [])]
}

describe('ajvMessage：ajv 错误本地化（第 12.7 节）', () => {
  it.each([
    [{ type: 'object', required: ['a'], properties: { a: { type: 'string' } } }, {}, '必填'],
    [{ type: 'string', pattern: '^[0-9]+$' }, 'x', '格式不正确'],
    [{ type: 'string', minLength: 3 }, 'ab', '至少 3 个字符'],
    [{ type: 'string', maxLength: 2 }, 'abc', '最多 2 个字符'],
    [{ type: 'number', minimum: 1 }, 0, '不能小于 1'],
    [{ type: 'number', maximum: 10 }, 11, '不能大于 10'],
    [{ type: 'number', exclusiveMinimum: 0 }, 0, '必须大于 0'],
    [{ type: 'number', exclusiveMaximum: 5 }, 5, '必须小于 5'],
    [{ type: 'array', minItems: 2 }, [1], '至少选择 2 项'],
    [{ type: 'array', maxItems: 1 }, [1, 2], '最多选择 1 项'],
    [{ type: 'string', enum: ['a', 'b'] }, 'c', '不是允许的选项'],
    [{ type: 'integer' }, 1.5, '类型不正确'],
    [{ type: 'string', format: 'email' }, 'a@', '邮箱格式不正确'],
    [{ type: 'string', format: 'date' }, '2026-13-01', '日期格式不正确'],
    [{ type: 'number', multipleOf: 0.5 }, 0.3, '必须是 0.5 的倍数'],
  ])('%j / %j → %s', async (schema, data, want) => {
    const i18n = await createI18n('zh-CN')
    const errs = errorsOf(schema, data)
    expect(errs.length).toBeGreaterThan(0)
    const msg = ajvMessage(errs[0] as ErrorObject, (k, o) => i18n.t(k, o))
    expect(msg).toBe(want)
    expect(msg).not.toMatch(/[a-z]{3}/)
  })

  it('en-US 下返回英文', async () => {
    const i18n = await createI18n('en-US')
    const [e] = errorsOf({ type: 'object', required: ['a'] }, {})
    expect(ajvMessage(e as ErrorObject, (k, o) => i18n.t(k, o))).toBe('Required')
  })

  it('非 ajv 关键字（CEL 规则、后端 fieldErrors）保留原消息', async () => {
    const i18n = await createI18n('zh-CN')
    const e: ErrorObject = { keyword: 'server', instancePath: '/a', schemaPath: '', params: {}, message: '名称重复' }
    expect(ajvMessage(e, (k, o) => i18n.t(k, o))).toBe('名称重复')
  })
})
