import type { ConfirmationParam } from '@zeokeel/api-client'
import { type FieldMeta, fieldsOf } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { objectOfCapability, paramRows } from './params.ts'

const fmt = { locale: 'zh-CN', timeZone: 'Asia/Shanghai', yes: '是', no: '否' }

const fields: FieldMeta[] = fieldsOf({
  type: 'object',
  properties: {
    name: { type: 'string', title: '商机名称' },
    stage: {
      type: 'string',
      title: '阶段',
      oneOf: [
        { const: 'lead', title: '线索' },
        { const: 'won', title: '赢单' },
      ],
    },
    expected_amount: { type: 'string', title: '预计金额', 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 },
    won_date: { type: 'string', format: 'date', title: '赢单日期' },
    owner: { type: 'string', format: 'uuid', title: '负责人', 'x-zeokeel-type': 'user' },
    customer: { type: 'string', format: 'uuid', title: '客户', 'x-zeokeel-ref': { object: 'customer' } },
    vip: { type: 'boolean', title: '重点客户' },
  },
} as never)

const p = (name: string, value: unknown, title = name): ConfirmationParam => ({ name, title, value })

describe('确认卡参数：业务名称 + 按字段类型格式化（ADR-217）', () => {
  it('标题：输入 Schema 的 title 优先，其次对象字段标题；值：选项标签、金额、日期、人员、关联记录、是非', () => {
    const rows = paramRows(
      [
        p('name', '华东精密扩容'),
        p('stage', 'lead'),
        p('expected_amount', '120000'),
        p('won_date', '2026-12-31'),
        p('owner', 'u-1'),
        p('customer', 'r-1'),
        p('vip', true),
      ],
      fields,
      fmt,
      {
        userName: (id) => (id === 'u-1' ? '张销售' : id),
        refTitle: (f, id) => (f === 'customer' && id === 'r-1' ? '甲公司' : undefined),
      },
    )
    expect(rows.map((r) => [r.title, r.text])).toEqual([
      ['商机名称', '华东精密扩容'],
      ['阶段', '线索'],
      ['预计金额', '¥120,000.00'],
      ['赢单日期', '2026-12-31'],
      ['负责人', '张销售'],
      ['客户', '甲公司'],
      ['重点客户', '是'],
    ])
  })

  it('输入 Schema 已有业务名称时不被字段标题覆盖；没有任何来源时退回键名，值按纯文本', () => {
    const rows = paramRows([p('name', 'x', '客户名称'), p('note', { a: 1 })], fields, fmt)
    expect(rows.map((r) => [r.title, r.text])).toEqual([
      ['客户名称', 'x'],
      ['note', '{"a":1}'],
    ])
  })

  it('关联记录、人员还没取到名称时显示原值，不报错', () => {
    const rows = paramRows([p('customer', 'r-9'), p('owner', 'u-9')], fields, fmt)
    expect(rows.map((r) => r.text)).toEqual(['r-9', 'u-9'])
  })

  it('多值人员按顿号连接', () => {
    const multi = fieldsOf({
      type: 'object',
      properties: {
        watchers: {
          type: 'array',
          title: '关注人',
          'x-zeokeel-type': 'multiuser',
          items: { type: 'string', format: 'uuid' },
        },
      },
    } as never)
    const rows = paramRows([p('watchers', ['u-1', 'u-2'])], multi, fmt, {
      userName: (id) => ({ 'u-1': '张三', 'u-2': '李四' })[id] ?? id,
    })
    expect(rows[0]?.text).toBe('张三、李四')
  })

  it('objectOfCapability：<app>.<对象>.<操作> 取出应用与对象；平台能力没有对象', () => {
    expect(objectOfCapability('crm.opportunity.create')).toEqual({ app: 'crm', object: 'opportunity' })
    expect(objectOfCapability('crm.opportunity.transition.win')).toEqual({ app: 'crm', object: 'opportunity' })
    expect(objectOfCapability('platform.user.create')).toBeUndefined()
    expect(objectOfCapability('crm.ui')).toBeUndefined()
  })
})
