import { describe, expect, it } from 'vitest'
import { manifestFromDsl, previewLists } from './preview.ts'

const res = (kind: string, name: string, spec: unknown, meta: Record<string, unknown> = {}) => ({
  apiVersion: 'paas.example.com/v1',
  kind,
  metadata: { name, id: `${kind.toLowerCase().slice(0, 3)}_${name}`, ...meta },
  spec,
})

const content = {
  resources: [
    res(
      'Application',
      'crm',
      { branding: { primaryColor: '#1A7F4B' }, timezone: 'Asia/Shanghai' },
      { title: '客户关系' },
    ),
    res(
      'Object',
      'customer',
      {
        titleField: 'name',
        schema: {
          type: 'object',
          required: ['name'],
          properties: {
            name: { type: 'string', title: '名称', 'x-zeokeel-db': { column: 'x' } },
            no: { type: 'string', 'x-zeokeel-type': 'autonumber', 'x-zeokeel-autonumber': { format: 'C{seq}' } },
            total: { type: 'string', 'x-zeokeel-formula': 'self.a' },
            sum: { type: 'string', 'x-zeokeel-rollup': { relation: 'opps', fn: 'sum' } },
            stage: { type: 'string', enum: ['new', 'won', 'lost'] },
          },
        },
        stateMachine: {
          field: 'stage',
          initial: 'new',
          transitions: [
            { name: 'win', title: '赢单', from: ['new'], to: 'won' },
            { name: 'lose', from: ['*'], to: 'lost', requiredFields: ['name'] },
          ],
        },
        relations: {
          opps: { object: 'opportunity', field: 'customer', title: '商机' },
          gone: { object: 'missing', field: 'x' },
        },
      },
      { title: '客户' },
    ),
    res('Object', 'opportunity', {
      history: false,
      schema: { type: 'object', properties: { customer: { type: 'string' } } },
    }),
    res('Object', 'note', { capabilities: { disabled: ['history'] } }),
    res(
      'View',
      'customers',
      { object: 'customer', type: 'table', table: { columns: ['name'], quickFilters: ['stage'] } },
      { title: '客户列表' },
    ),
    res('View', 'orphan', { object: 'missing', type: 'table' }),
    res(
      'Form',
      'customer_form',
      { object: 'customer', layout: { type: 'VerticalLayout', elements: [] } },
      { title: '客户表单' },
    ),
    res('Navigation', 'main', {
      items: [
        { object: 'customer' },
        { view: 'orphan' },
        { builtin: 'todo' },
        { title: '分组', children: [{ object: 'missing' }] },
        { title: '销售', children: [{ view: 'customers' }, { object: 'missing' }] },
      ],
    }),
  ],
}

describe('manifestFromDsl（第 14.6 节第 ③ 步：按应用管理员视角生成预览 manifest，与后端 ui.manifest 结构一致）', () => {
  const m = manifestFromDsl('crm', content)

  it('对象：保持 DSL 顺序，去掉字段的 x-zeokeel-db，标注 x-zeokeel-access（计算字段、自动编号、状态字段只读）', () => {
    expect(Object.keys(m.objects)).toEqual(['customer', 'opportunity', 'note'])
    const c = m.objects.customer
    expect(c?.id).toBe('obj_customer')
    expect(c?.title).toBe('客户')
    expect(c?.titleField).toBe('name')
    const p = c?.schema.properties ?? {}
    expect(p.name).toEqual({ type: 'string', title: '名称', 'x-zeokeel-access': 'write' })
    expect(p.no?.['x-zeokeel-access']).toBe('read')
    expect(p.total?.['x-zeokeel-access']).toBe('read')
    expect(p.sum?.['x-zeokeel-access']).toBe('read')
    expect(p.stage?.['x-zeokeel-access']).toBe('read')
    expect(c?.schema.required).toEqual(['name'])
    expect(m.objects.note?.schema).toEqual({ type: 'object', properties: {} })
  })

  it('状态机：from 中的 "*" 展开为除 to 以外的全部状态', () => {
    expect(m.objects.customer?.stateMachine).toEqual({
      field: 'stage',
      initial: 'new',
      transitions: [
        { name: 'win', title: '赢单', from: ['new'], to: 'won' },
        { name: 'lose', from: ['new', 'won'], to: 'lost', requiredFields: ['name'] },
      ],
    })
  })

  it('反向关系只含存在的目标对象；history 按应用默认、对象覆盖与禁用能力', () => {
    expect(m.objects.customer?.relations).toEqual({ opps: { object: 'opportunity', field: 'customer', title: '商机' } })
    expect(m.objects.customer?.history).toBe(true)
    expect(m.objects.opportunity?.history).toBe(false)
    expect(m.objects.note?.history).toBe(false)
  })

  it('objectIds、视图与表单（只含所属对象存在的项），timeZone 与 app', () => {
    expect(m.objectIds).toEqual({ obj_customer: 'customer', obj_opportunity: 'opportunity', obj_note: 'note' })
    expect(Object.keys(m.views ?? {})).toEqual(['customers'])
    expect(m.views?.customers).toEqual({
      id: 'vie_customers',
      title: '客户列表',
      spec: { object: 'customer', type: 'table', table: { columns: ['name'], quickFilters: ['stage'] } },
    })
    expect(m.forms?.customer_form?.title).toBe('客户表单')
    expect(m.timeZone).toBe('Asia/Shanghai')
    expect(m.app?.title).toBe('客户关系')
    expect(m.app?.branding).toEqual({
      title: '客户关系',
      primaryColor: '#1A7F4B',
      navLayout: 'sidebar',
      home: 'auto',
      density: 'comfortable',
    })
    expect(m.app?.launched).toBe(false)
  })

  it('Navigation 按第 5.12 节过滤：不存在的对象、视图不出现，子项全部被过滤的分组去掉', () => {
    expect(m.navigation).toEqual({
      items: [{ object: 'customer' }, { builtin: 'todo' }, { title: '销售', children: [{ view: 'customers' }] }],
    })
  })

  it('空 DSL：没有对象，没有 Navigation', () => {
    const e = manifestFromDsl('x', { resources: [] })
    expect(e.objects).toEqual({})
    expect(e.navigation).toBeUndefined()
    expect(e.app?.branding.title).toBe('x')
  })
})

describe('previewLists（列表预览：列与筛选，示例行为空）', () => {
  it('每个对象一项：有 table 视图时取第一个视图的列与快捷筛选，否则自动生成', () => {
    const m = manifestFromDsl('crm', content)
    const lists = previewLists(m)
    expect(lists.map((l) => [l.object, l.view, l.title])).toEqual([
      ['customer', 'customers', '客户列表'],
      ['opportunity', undefined, 'opportunity'],
      ['note', undefined, 'note'],
    ])
    expect(lists[0]?.columns.map((c) => c.name)).toEqual(['name'])
    expect(lists[1]?.columns.map((c) => c.name)).toEqual(['customer'])
  })
})
