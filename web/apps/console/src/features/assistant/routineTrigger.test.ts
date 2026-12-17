import type { Routine } from '@zeokeel/api-client'
import type { FieldMeta } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import {
  conditionSummary,
  dateFields,
  rowsFromFilter,
  triggerFormFrom,
  triggerFromForm,
  validateTriggerForm,
} from './routineTrigger.ts'

const field = (
  name: string,
  title: string,
  type: FieldMeta['type'],
  options: FieldMeta['options'] = [],
): FieldMeta => ({
  name,
  title,
  type,
  access: 'read',
  required: false,
  readOnly: false,
  options,
  schema: {},
})

const FIELDS: FieldMeta[] = [
  field('title', '合同名称', 'text'),
  field('stage', '状态', 'enum', [
    { value: 'draft', title: '草稿' },
    { value: 'signed', title: '已签约' },
  ]),
  field('amount', '金额', 'money'),
  field('end_date', '到期日', 'date'),
  field('remind_at', '提醒时间', 'datetime'),
]
const OPS: Record<string, string> = { eq: '等于', gt: '大于', contains: '包含', is_null: '为空' }
const opLabel = (op: string) => OPS[op] ?? op

describe('定时任务触发方式（第 21.13.2 节，ADR-286）', () => {
  it('缺省是按时间；旧定时任务没有 trigger 也按时间', () => {
    const f = triggerFormFrom(undefined)
    expect(f.mode).toBe('schedule')
    expect(triggerFromForm(f, { fields: FIELDS, opLabel })).toBeUndefined()
    expect(triggerFormFrom({ trigger: { kind: 'schedule' } } as Routine).mode).toBe('schedule')
  })

  it('记录新建或变化：事件、限定字段、条件 → trigger，附业务显示名', () => {
    const f = {
      ...triggerFormFrom(undefined),
      mode: 'event' as const,
      eventKind: 'record' as const,
      app: 'crm',
      object: 'contract',
      events: ['created', 'updated'] as const,
      fields: ['stage'],
      conditions: [
        { field: 'stage', op: 'eq' as const, value: 'signed' },
        { field: 'amount', op: 'gt' as const, value: 100000 },
      ],
      perRecordDaily: 2,
    }
    const tr = triggerFromForm(f, { fields: FIELDS, opLabel, appTitle: '客户管理', objectTitle: '合同' })
    expect(tr).toEqual({
      kind: 'record',
      app: 'crm',
      object: 'contract',
      events: ['created', 'updated'],
      fields: ['stage'],
      filter: {
        and: [
          { field: 'stage', op: 'eq', value: 'signed' },
          { field: 'amount', op: 'gt', value: '100000' },
        ],
      },
      labels: { app: '客户管理', object: '合同', fields: '状态', filter: '状态 等于 已签约，且 金额 大于 100000' },
    })
  })

  it('没选修改时不带限定字段；没有条件时不带 filter', () => {
    const f = {
      ...triggerFormFrom(undefined),
      mode: 'event' as const,
      eventKind: 'record' as const,
      app: 'crm',
      object: 'contract',
      events: ['created'] as const,
      fields: ['stage'],
    }
    const tr = triggerFromForm(f, { fields: FIELDS, opLabel, objectTitle: '合同' })
    expect(tr?.fields).toBeUndefined()
    expect(tr?.filter).toBeUndefined()
    expect(tr?.labels?.filter).toBeUndefined()
  })

  it('日期快到时：字段类型从字段元数据来，提前天数', () => {
    const f = {
      ...triggerFormFrom(undefined),
      mode: 'event' as const,
      eventKind: 'date' as const,
      app: 'crm',
      object: 'contract',
      dateField: 'remind_at',
      daysBefore: 3,
    }
    expect(triggerFromForm(f, { fields: FIELDS, opLabel, objectTitle: '合同' })).toEqual({
      kind: 'date',
      app: 'crm',
      object: 'contract',
      field: 'remind_at',
      fieldType: 'datetime',
      daysBefore: 3,
      labels: { object: '合同', field: '提醒时间' },
    })
    expect(dateFields(FIELDS).map((x) => x.name)).toEqual(['end_date', 'remind_at'])
  })

  it('收到新待办：来源可选', () => {
    const f = {
      ...triggerFormFrom(undefined),
      mode: 'event' as const,
      eventKind: 'todo' as const,
      todoSource: 'approval' as const,
    }
    expect(triggerFromForm(f, { fields: [], opLabel })).toEqual({ kind: 'todo', source: 'approval' })
    expect(triggerFromForm({ ...f, todoSource: '' }, { fields: [], opLabel })).toEqual({ kind: 'todo' })
  })

  it('校验：记录触发要选应用、对象、至少一种情况；日期触发要选字段', () => {
    const base = { ...triggerFormFrom(undefined), mode: 'event' as const }
    expect(validateTriggerForm({ ...base, eventKind: 'record', events: [] })).toEqual(['app', 'object', 'events'])
    expect(validateTriggerForm({ ...base, eventKind: 'date', app: 'crm', object: 'c' })).toEqual(['dateField'])
    expect(validateTriggerForm({ ...base, eventKind: 'todo' })).toEqual([])
    expect(validateTriggerForm(triggerFormFrom(undefined))).toEqual([])
  })

  it('编辑已有的事件触发：表单还原（含条件行）', () => {
    const f = triggerFormFrom({
      trigger: {
        kind: 'record',
        app: 'crm',
        object: 'contract',
        events: ['updated'],
        fields: ['stage'],
        filter: { and: [{ field: 'stage', op: 'eq', value: 'signed' }] },
      },
      perRecordDaily: 3,
    } as Routine)
    expect(f).toMatchObject({
      mode: 'event',
      eventKind: 'record',
      app: 'crm',
      object: 'contract',
      events: ['updated'],
      fields: ['stage'],
      conditions: [{ field: 'stage', op: 'eq', value: 'signed' }],
      perRecordDaily: 3,
    })
    expect(rowsFromFilter({ field: 'a', op: 'eq', value: 1 })).toEqual([{ field: 'a', op: 'eq', value: 1 }])
    expect(rowsFromFilter({ or: [{ field: 'a', op: 'eq', value: 1 }] })).toEqual([])
  })

  it('条件摘要：枚举显示选项名，为空不带值', () => {
    expect(
      conditionSummary(
        [
          { field: 'stage', op: 'eq', value: 'signed' },
          { field: 'title', op: 'is_null', value: true },
        ],
        FIELDS,
        opLabel,
      ),
    ).toBe('状态 等于 已签约，且 合同名称 为空')
  })
})
