import { createCel } from '@zeokeel/cel'
import { describe, expect, it, vi } from 'vitest'
import type { ObjectSchema } from './schema.ts'
import { createDefaults, defaultUiSchema, formSchema, prepareUiSchema, UnknownConditionError } from './uischema.ts'

const user = { id: 'u1', roles: ['sales'], departments: ['d1'] }
const cel = createCel({ timeZone: 'Asia/Shanghai' })
const ctx = { cel, user, types: { stage: 'enum', n: 'integer' } as const, now: () => new Date('2026-12-10T00:00:00Z') }

const schema: ObjectSchema = {
  type: 'object',
  required: ['name', 'secret'],
  properties: {
    name: { type: 'string', title: '名称', 'x-zeokeel-access': 'write' },
    stage: { type: 'string', oneOf: [{ const: 'lead' }], 'x-zeokeel-access': 'write' },
    total: { type: 'string', readOnly: true, 'x-zeokeel-type': 'money' },
    secret: { type: 'string', 'x-zeokeel-access': 'none' },
    note: { type: 'string', 'x-zeokeel-access': 'read' },
  },
}

describe('defaultUiSchema（未定义 Form 时自动生成，第 5.10 节）', () => {
  it('每个非只读、可读字段一个 Control，放在 VerticalLayout 中；排除状态字段', () => {
    expect(defaultUiSchema(schema, { exclude: ['stage'] })).toEqual({
      type: 'VerticalLayout',
      elements: [
        { type: 'Control', scope: '#/properties/name' },
        { type: 'Control', scope: '#/properties/note' },
      ],
    })
  })
})

describe('formSchema（字段权限在渲染时自动生效）', () => {
  it('去掉不可读字段，只读字段标为 readOnly，去掉排除的字段并同步 required', () => {
    const s = formSchema(schema, { exclude: ['stage'] })
    expect(Object.keys(s.properties ?? {})).toEqual(['name', 'total', 'note'])
    expect(s.properties?.note?.readOnly).toBe(true)
    expect(s.required).toEqual(['name'])
    // 不修改原 schema
    expect(schema.properties?.note?.readOnly).toBeUndefined()
  })
})

describe('新建表单的必填与默认值（第 12.3.4 节）', () => {
  const withDefaults: ObjectSchema = {
    type: 'object',
    required: ['name', 'level', 'owner', 'day'],
    properties: {
      name: { type: 'string', 'x-zeokeel-access': 'write' },
      level: { type: 'string', default: 'normal', 'x-zeokeel-access': 'write' },
      owner: { type: 'string', format: 'uuid', default: '$me', 'x-zeokeel-access': 'write' },
      day: { type: 'string', format: 'date', default: '$today', 'x-zeokeel-access': 'write' },
      qty: { type: 'integer', default: 1, 'x-zeokeel-access': 'write' },
      vip: { type: 'boolean', default: false, 'x-zeokeel-access': 'write' },
      hidden: { type: 'string', default: 'x', 'x-zeokeel-access': 'none' },
      ro: { type: 'string', default: 'y', 'x-zeokeel-access': 'read' },
    },
  }
  it('create 模式：有 default 的字段不再必填；edit 模式保留', () => {
    expect(formSchema(withDefaults, { mode: 'create' }).required).toEqual(['name'])
    expect(formSchema(withDefaults, { mode: 'edit' }).required).toEqual(['name', 'level', 'owner', 'day'])
    expect(formSchema(withDefaults).required).toEqual(['name', 'level', 'owner', 'day'])
  })
  it('createDefaults：只预填可写字段的常量默认值，$me / $today 等运行时默认值不预填', () => {
    expect(createDefaults(withDefaults)).toEqual({ level: 'normal', qty: 1, vip: false })
    expect(createDefaults(withDefaults, { exclude: ['qty'] })).toEqual({ level: 'normal', vip: false })
  })
})

describe('prepareUiSchema：x-zeokeel-cel → ValidateFunctionCondition（第 12.3.3 节）', () => {
  const ui = {
    type: 'VerticalLayout',
    elements: [
      {
        type: 'Control',
        scope: '#/properties/name',
        rule: {
          effect: 'HIDE',
          condition: {
            type: 'x-zeokeel-cel',
            expression: "has(self.stage) && self.stage == 'won'",
            'x-zeokeel-access': 'write',
          },
        },
      },
      { type: 'Control', scope: '#/properties/secret' },
    ],
  }

  it('转换后不再有 x-zeokeel-cel 条件，validate 用 CEL 求值', () => {
    const out = prepareUiSchema(ui, schema, ctx) as {
      elements: Array<{ rule?: { condition: Record<string, unknown> } }>
    }
    const cond = out.elements[0]?.rule?.condition as { scope: string; validate: (c: unknown) => boolean; type?: string }
    expect(cond.type).toBeUndefined()
    expect(cond.scope).toBe('#')
    expect(cond.validate({ fullData: { stage: 'won' } })).toBe(true)
    expect(cond.validate({ fullData: { stage: 'lead' } })).toBe(false)
  })

  it('self 去掉值为 null / undefined 的键', () => {
    const out = prepareUiSchema(ui, schema, ctx) as { elements: Array<{ rule?: { condition: unknown } }> }
    const cond = out.elements[0]?.rule?.condition as { validate: (c: unknown) => boolean }
    expect(cond.validate({ fullData: { stage: null } })).toBe(false)
  })

  it('可以使用 user 变量', () => {
    const out = prepareUiSchema(
      {
        type: 'Control',
        scope: '#/properties/name',
        rule: { effect: 'SHOW', condition: { type: 'x-zeokeel-cel', expression: "'sales' in user.roles" } },
      },
      schema,
      ctx,
    ) as { rule: { condition: { validate: (c: unknown) => boolean } } }
    expect(out.rule.condition.validate({ fullData: {} })).toBe(true)
  })

  it('求值出错按 false 处理并在控制台告警', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const out = prepareUiSchema(
      {
        type: 'Control',
        scope: '#/properties/name',
        rule: { effect: 'SHOW', condition: { type: 'x-zeokeel-cel', expression: 'self.missing == 1' } },
      },
      schema,
      ctx,
    ) as { rule: { condition: { validate: (c: unknown) => boolean } } }
    expect(out.rule.condition.validate({ fullData: {} })).toBe(false)
    expect(warn).toHaveBeenCalled()
    warn.mockRestore()
  })

  it('AND / OR 中的 x-zeokeel-cel 同样转换；标准 schema 条件保留', () => {
    const out = prepareUiSchema(
      {
        type: 'Control',
        scope: '#/properties/name',
        rule: {
          effect: 'DISABLE',
          condition: {
            type: 'AND',
            conditions: [
              { type: 'x-zeokeel-cel', expression: 'true' },
              { scope: '#/properties/stage', schema: { const: 'lead' }, failWhenUndefined: true },
            ],
          },
        },
      },
      schema,
      ctx,
    ) as { rule: { condition: { conditions: Array<Record<string, unknown>> } } }
    expect(typeof out.rule.condition.conditions[0]?.validate).toBe('function')
    expect(out.rule.condition.conditions[1]?.schema).toEqual({ const: 'lead' })
  })

  it('不可读字段的 Control 被移除', () => {
    const out = prepareUiSchema(ui, schema, ctx) as { elements: unknown[] }
    expect(out.elements).toHaveLength(1)
  })

  it('未知条件类型报错而不是渲染', () => {
    expect(() =>
      prepareUiSchema(
        { type: 'Control', scope: '#/properties/name', rule: { effect: 'HIDE', condition: { type: 'x-custom' } } },
        schema,
        ctx,
      ),
    ).toThrow(UnknownConditionError)
    expect(() =>
      prepareUiSchema(
        { type: 'Control', scope: '#/properties/name', rule: { effect: 'HIDE', condition: { scope: '#' } } },
        schema,
        ctx,
      ),
    ).toThrow(UnknownConditionError)
  })

  it('LEAF 条件保留', () => {
    expect(() =>
      prepareUiSchema(
        {
          type: 'Control',
          scope: '#/properties/name',
          rule: { effect: 'HIDE', condition: { type: 'LEAF', scope: '#/properties/stage', expectedValue: 'x' } },
        },
        schema,
        ctx,
      ),
    ).not.toThrow()
  })
})
