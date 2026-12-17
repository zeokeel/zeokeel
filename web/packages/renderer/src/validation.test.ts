import { createCel } from '@zeokeel/cel'
import { describe, expect, it, vi } from 'vitest'
import type { ObjectSchema } from './schema.ts'
import { celErrors, serverOnlyExpr } from './validation.ts'

const cel = createCel({ timeZone: 'Asia/Shanghai' })
const user = { id: 'u1', roles: [], departments: [] }
const now = new Date('2026-12-10T00:00:00Z')

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    discount: { type: 'number', 'x-zeokeel-type': 'percent' },
    reason: { type: 'string' },
    qty: {
      type: 'integer',
      'x-zeokeel-validations': [{ rule: 'self > 0', message: '数量必须为正' }],
    },
    amount: { type: 'string', 'x-zeokeel-type': 'money' },
  },
  'x-zeokeel-validations': [
    {
      rule: '!has(self.discount) || self.discount <= 0.3 || (has(self.reason) && size(self.reason) > 0)',
      message: '折扣超过 30% 必须填写理由',
      reason: 'FieldValueRequired',
      fieldPath: '.reason',
    },
    { rule: 'self.amount >= oldSelf.amount', message: '金额不能减少' },
    {
      rule: '!oldSelf.hasValue() || self.qty >= oldSelf.value().qty',
      message: '数量不能减少',
      optionalOldSelf: true,
    },
  ],
}

describe('celErrors（x-zeokeel-validations 的客户端执行，第 5.5.5 节）', () => {
  it('对象级规则失败归属 fieldPath', () => {
    const errs = celErrors(schema, {
      mode: 'create',
      data: { discount: 0.5 },
      cel,
      user,
      now,
      timeZone: 'Asia/Shanghai',
    })
    expect(errs).toEqual([
      expect.objectContaining({
        instancePath: '/reason',
        message: '折扣超过 30% 必须填写理由',
        keyword: 'x-zeokeel-validations',
      }),
    ])
  })

  it('通过时无错误；状态转换规则新建时不执行', () => {
    expect(
      celErrors(schema, {
        mode: 'create',
        data: { discount: 0.5, reason: '大客户', amount: '1' },
        cel,
        user,
        now,
        timeZone: 'UTC',
      }),
    ).toEqual([])
  })

  it('更新时执行状态转换规则；没有 fieldPath 时归属对象（instancePath 为空）', () => {
    const errs = celErrors(schema, {
      mode: 'update',
      data: { amount: '5', qty: 1 },
      oldData: { amount: '10', qty: 2 },
      cel,
      user,
      now,
      timeZone: 'UTC',
    })
    expect(errs.map((e) => [e.instancePath, e.message])).toEqual([
      ['', '金额不能减少'],
      ['', '数量不能减少'],
    ])
  })

  it('optionalOldSelf 规则新建时也执行（oldSelf 为 none）', () => {
    expect(celErrors(schema, { mode: 'create', data: { qty: 1 }, cel, user, now, timeZone: 'UTC' })).toEqual([])
  })

  it('字段级规则只在字段有值时执行，self 为字段值', () => {
    expect(celErrors(schema, { mode: 'create', data: {}, cel, user, now, timeZone: 'UTC' })).toEqual([])
    const errs = celErrors(schema, { mode: 'create', data: { qty: 0 }, cel, user, now, timeZone: 'UTC' })
    expect(errs).toEqual([expect.objectContaining({ instancePath: '/qty', message: '数量必须为正' })])
  })

  it('求值出错视为失败', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const s: ObjectSchema = {
      type: 'object',
      properties: {},
      'x-zeokeel-validations': [{ rule: 'user.nope > 1', message: '出错' }],
    }
    expect(celErrors(s, { mode: 'create', data: {}, cel, user, now, timeZone: 'UTC' })).toHaveLength(1)
    warn.mockRestore()
  })
})

describe('空值不触发规则（第 5.15.1 节：NULL 不出现在 self 中）', () => {
  const asset: ObjectSchema = {
    type: 'object',
    required: ['original_value', 'purchase_date'],
    properties: {
      name: { type: 'string', 'x-zeokeel-validations': [{ rule: 'size(self) >= 2', message: '名称至少 2 个字' }] },
      original_value: { type: 'string', 'x-zeokeel-type': 'money' },
      purchase_date: { type: 'string', format: 'date' },
    },
    'x-zeokeel-validations': [
      { rule: 'self.original_value >= 0.0', message: '原值不能为负数', fieldPath: '.original_value' },
      { rule: 'self.purchase_date <= now', message: '购置日期不能晚于今天', fieldPath: '.purchase_date' },
    ],
  }
  const run = (data: Record<string, unknown>) =>
    celErrors(asset, { mode: 'create', data, cel, user, now, timeZone: 'Asia/Shanghai' }).map((e) => e.message)

  it('空表单：访问空字段的对象级规则跳过（必填由"必填"报告），不报规则错误', () => {
    expect(run({})).toEqual([])
    expect(run({ original_value: '', purchase_date: null })).toEqual([])
  })
  it('非必填字段为空时同样跳过访问它的对象级规则', () => {
    const s: ObjectSchema = {
      type: 'object',
      properties: { a: { type: 'integer' }, b: { type: 'integer' } },
      'x-zeokeel-validations': [
        { rule: 'self.a <= self.b', message: 'a 不能大于 b' },
        { rule: '!has(self.a) || self.a > 0', message: 'a 必须为正' },
      ],
    }
    const r = (data: Record<string, unknown>) =>
      celErrors(s, { mode: 'create', data, cel, user, now, timeZone: 'UTC' }).map((e) => e.message)
    expect(r({ a: 5 })).toEqual([])
    expect(r({ a: 5, b: 1 })).toEqual(['a 不能大于 b'])
    expect(r({ a: -1, b: '' })).toEqual(['a 必须为正'])
  })
  it('更新：旧记录中为空的字段在 oldSelf 中同样跳过；未改动的空字符串按原值（服务端保留 ""）', () => {
    const s: ObjectSchema = {
      type: 'object',
      properties: { a: { type: 'integer' }, t: { type: 'string' } },
      'x-zeokeel-validations': [
        { rule: 'self.a >= oldSelf.a', message: 'a 不能减少' },
        { rule: 'size(self.t) > 0', message: 't 不能为空串' },
      ],
    }
    const r = (data: Record<string, unknown>, oldData: Record<string, unknown>) =>
      celErrors(s, { mode: 'update', data, oldData, cel, user, now, timeZone: 'UTC' }).map((e) => e.message)
    expect(r({ a: 1 }, { a: null })).toEqual([])
    expect(r({ a: 1 }, { a: 2 })).toEqual(['a 不能减少'])
    // 表单清空的字段提交为 null：跳过
    expect(r({ a: 1, t: '' }, { a: 1, t: 'x' })).toEqual([])
    // 原值就是 ""（经 API 写入）且未改动：不提交，服务端 self.t 为 ""，规则照常执行
    expect(r({ a: 1, t: '' }, { a: 1, t: '' })).toEqual(['t 不能为空串'])
  })
  it('空字符串等同未填，字段级规则不执行', () => {
    expect(run({ name: '' })).toEqual([])
  })
  it('字段有值时规则照常执行', () => {
    expect(run({ original_value: '-1', purchase_date: '2099-01-01', name: '甲' })).toEqual([
      '原值不能为负数',
      '购置日期不能晚于今天',
      '名称至少 2 个字',
    ])
  })
})

describe('serverOnlyExpr（跨对象变量的规则界面不求值，ADR-062）', () => {
  it('词法识别顶层 ref / parent / children，忽略字段选择与字符串', () => {
    expect(serverOnlyExpr('!has(ref.item.active) || ref.item.active')).toBe(true)
    expect(serverOnlyExpr('self.qty <= parent.limit')).toBe(true)
    expect(serverOnlyExpr('children.lines.size() > 0')).toBe(true)
    // 工作日函数只在服务端求值（ADR-090）
    expect(serverOnlyExpr('workdaysBetween(self.a, self.b) <= 5')).toBe(true)
    expect(serverOnlyExpr('self.ref == "ref.x" && self . parent > 0')).toBe(false)
    expect(serverOnlyExpr("self.note != 'children'")).toBe(false)
    expect(serverOnlyExpr('self.qty > 0')).toBe(false)
  })

  it('未经 manifest 标注（如构建预览直接取 DSL）的跨对象规则也不在界面求值', () => {
    const s: ObjectSchema = {
      type: 'object',
      properties: { qty: { type: 'integer' } },
      'x-zeokeel-validations': [{ rule: '!has(ref.item.active) || ref.item.active', message: '该物品已停用' }],
    }
    expect(celErrors(s, { mode: 'create', data: { qty: 1 }, cel, user, now, timeZone: 'Asia/Shanghai' })).toEqual([])
  })
})
