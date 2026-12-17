import { describe, expect, it } from 'vitest'
import type { UiManifest } from './manifest.ts'
import type { ObjectSchema } from './schema.ts'
import {
  calendarEvents,
  detailSections,
  formFor,
  needsDialog,
  relatedQuery,
  transitionArgs,
  transitionSchema,
  viewColumns,
} from './viewmodel.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    stage: { type: 'string', oneOf: [{ const: 'a' }] },
    contract: { type: 'string', format: 'uuid', 'x-zeokeel-type': 'file', title: '合同' },
    secret: { type: 'string', 'x-zeokeel-access': 'none' },
    start: { type: 'string', format: 'date' },
    end: { type: 'string', format: 'date-time' },
  },
}

const manifest: UiManifest = {
  objects: {
    deal: {
      title: '商机',
      titleField: 'name',
      schema,
      history: true,
      relations: { lines: { object: 'line', field: 'deal', title: '明细' } },
      stateMachine: { field: 'stage', transitions: [] },
    },
  },
  forms: {
    deal_create: { spec: { object: 'deal', purpose: ['create'], uischema: { type: 'VerticalLayout', elements: [] } } },
    deal_edit: { spec: { object: 'deal', purpose: ['edit'], uischema: { type: 'Group', elements: [] } } },
    deal_view: { spec: { object: 'deal', purpose: ['view'], uischema: { type: 'Group', elements: [] } } },
  },
  views: {
    deal_detail: {
      spec: { object: 'deal', type: 'detail', detail: { sections: [{ type: 'fields', fields: ['name'] }] } },
    },
  },
}

describe('viewColumns', () => {
  it('View.table.columns 指定列与宽度；不可读字段忽略', () => {
    const r = viewColumns(schema, { columns: ['name', { field: 'stage', width: 120 }, 'secret', 'nope'] })
    expect(r.columns.map((c) => c.name)).toEqual(['name', 'stage'])
    expect(r.widths).toEqual({ stage: 120 })
  })

  it('没有配置时为前 8 个可读字段', () => {
    expect(viewColumns(schema).columns.map((c) => c.name)).toEqual(['name', 'stage', 'contract', 'start', 'end'])
  })
})

describe('formFor', () => {
  it('按 purpose 选择 Form；没有时为 undefined', () => {
    expect(formFor(manifest, 'deal', 'create')?.type).toBe('VerticalLayout')
    expect(formFor(manifest, 'deal', 'edit')?.type).toBe('Group')
    expect(formFor(manifest, 'other', 'edit')).toBeUndefined()
  })
})

describe('detailSections', () => {
  it('对象有 detail View 时使用其 sections', () => {
    expect(detailSections(manifest, 'deal')).toEqual([{ type: 'fields', fields: ['name'] }])
  })

  it('自动生成：全部字段 + 反向关系 + 历史 + 附件 + 审批记录（第 5.11 节）', () => {
    const m: UiManifest = { ...manifest, views: {} }
    expect(detailSections(m, 'deal')).toEqual([
      { type: 'fields' },
      { type: 'related', relation: 'lines', title: '明细' },
      { type: 'history' },
      { type: 'files' },
      { type: 'approvals' },
    ])
  })
})

describe('流转对话框（第 10.4.3 节：{id, row_version, ...requiredFields, ...input, comment?}）', () => {
  const t = {
    name: 'lose',
    from: ['*'],
    to: 'lost',
    requiredFields: ['contract'],
    input: { type: 'object' as const, required: ['why'], properties: { why: { type: 'string', title: '原因' } } },
  }

  it('needsDialog：有 requiredFields 或 input 时需要填写', () => {
    expect(needsDialog(t)).toBe(true)
    expect(needsDialog({ name: 'x', from: [], to: 'y' })).toBe(false)
  })

  it('transitionSchema 合并必填字段、输入参数与备注', () => {
    const s = transitionSchema(schema, t)
    expect(Object.keys(s.properties ?? {})).toEqual(['contract', 'why', 'comment'])
    expect(s.required).toEqual(['contract', 'why'])
  })

  it('transitionSchema 的备注标题由调用方传入（i18n 的 form.comment），不写死中文', () => {
    expect(transitionSchema(schema, t, 'Comment').properties?.comment?.title).toBe('Comment')
  })

  it('transitionArgs 附加 id 与 row_version，省略空值', () => {
    expect(transitionArgs({ id: 'r1', row_version: 2 }, { why: '贵', comment: '' })).toEqual({
      id: 'r1',
      row_version: 2,
      why: '贵',
    })
  })
})

describe('calendarEvents', () => {
  it('日期字段直接使用；日期时间按时区取当地日期；无开始值的记录忽略', () => {
    const ev = calendarEvents(
      [
        { id: 'r1', name: '甲', start: '2026-12-10', end: '2026-12-11T20:00:00Z' },
        { id: 'r2', name: '乙' },
      ],
      { startField: 'start', endField: 'end', titleField: 'name' },
      'Asia/Shanghai',
    )
    expect(ev).toEqual([{ id: 'r1', title: '甲', start: '2026-12-10', end: '2026-12-12' }])
  })
  it('标题字段是枚举时显示选项标题，是引用时显示被引用记录的标题（expand）', () => {
    const schema = {
      type: 'object' as const,
      properties: {
        at: { type: 'string', format: 'date' },
        round: { type: 'string', oneOf: [{ const: 'first', title: '初试' }] },
        cand: { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'candidate' } },
      },
    }
    const rows = [{ id: 'r1', at: '2026-12-10', round: 'first', cand: { id: 'c1', title: '张三' } }]
    expect(calendarEvents(rows, { startField: 'at', titleField: 'round' }, 'UTC', schema)[0]?.title).toBe('初试')
    expect(calendarEvents(rows, { startField: 'at', titleField: 'cand' }, 'UTC', schema)[0]?.title).toBe('张三')
  })
})

describe('relatedQuery（详情页关联记录子表）', () => {
  const child: ObjectSchema = {
    type: 'object',
    properties: {
      name: { type: 'string', title: '款项名称' },
      contract: { type: 'string', format: 'uuid', title: '合同', 'x-zeokeel-ref': { object: 'contract' } },
      supplier: { type: 'string', format: 'uuid', title: '供应商', 'x-zeokeel-ref': { object: 'supplier' } },
      amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money' },
    },
  } as ObjectSchema
  it('不显示指回父记录的关联列；其他 ref 列 expand 以显示被引用记录的标题', () => {
    const r = relatedQuery(child, 'contract', 'c1')
    expect(r.columns.map((c) => c.name)).toEqual(['name', 'supplier', 'amount'])
    expect(r.args).toMatchObject({
      fields: ['name', 'supplier', 'amount'],
      expand: ['supplier'],
      filter: { field: 'contract', op: 'eq', value: 'c1' },
    })
  })
})
