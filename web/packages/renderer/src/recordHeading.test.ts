import { describe, expect, it } from 'vitest'
import { detailHighlights, formHeading, plainRecordTitle, splitBlankFields } from './recordHeading.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    note: { type: 'string', title: '备注' },
    level: { type: 'string', title: '等级', enum: ['A', 'B'] },
    stage: { type: 'string', title: '阶段', enum: ['new', 'won'] },
    owner_id: { type: 'string', format: 'uuid', title: '负责人', 'x-zeokeel-type': 'user' },
    amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money' },
    due: { type: 'string', format: 'date', title: '到期日' },
    phone: { type: 'string', title: '电话', 'x-zeokeel-type': 'phone' },
    region: { type: 'string', title: '区域', enum: ['east', 'west'] },
  },
}
const fields = fieldsOf(schema)

describe('splitBlankFields（详情页空字段收起，ADR-138）', () => {
  it('按声明顺序分为有值与空值；空串、空数组、null 都算空', () => {
    const s = splitBlankFields(fields.slice(0, 3), { name: '甲', note: '', level: null })
    expect(s.filled.map((f) => f.name)).toEqual(['name'])
    expect(s.blank.map((f) => f.name)).toEqual(['note', 'level'])
    expect(splitBlankFields(fields.slice(0, 1), { name: [] }).blank).toHaveLength(1)
  })
})

describe('detailHighlights（详情页头的关键字段，ADR-138）', () => {
  const rec = {
    name: '甲',
    note: '说明',
    level: 'A',
    stage: 'new',
    owner_id: 'u1',
    amount: '100',
    due: '2026-12-01',
    phone: '123',
    region: 'east',
  }
  it('取有值的选项、人员、金额、日期类字段，最多 4 个；排除标题字段与状态字段', () => {
    const h = detailHighlights(fields, rec, { titleField: 'name', stateField: 'stage' })
    expect(h.map((f) => f.name)).toEqual(['level', 'owner_id', 'amount', 'due'])
  })
  it('空值不入选，顺延下一个', () => {
    const h = detailHighlights(fields, { ...rec, owner_id: null }, { titleField: 'name', stateField: 'stage' })
    expect(h.map((f) => f.name)).toEqual(['level', 'amount', 'due', 'region'])
  })
  it('没有合适字段时为空', () => {
    expect(detailHighlights(fields.slice(0, 2), rec, {})).toEqual([])
  })
})

describe('formHeading（新建 / 编辑页标题，ADR-138）', () => {
  const t = (k: string, o?: Record<string, unknown>) =>
    k === 'runtime.create'
      ? `新建${o?.object}`
      : k === 'runtime.detail.editTitle'
        ? `编辑：${o?.title}`
        : k === 'runtime.detail.newCrumb'
          ? '新建'
          : '编辑'
  it('新建："新建<对象>"，面包屑 "<对象> / 新建"', () => {
    expect(formHeading(t, { mode: 'create', objectTitle: '客户' })).toEqual({ title: '新建客户', crumb: '新建' })
  })
  it('编辑："编辑：<记录标题>"，面包屑 "<对象> / <记录标题> / 编辑"', () => {
    expect(formHeading(t, { mode: 'edit', objectTitle: '客户', recordTitle: '甲公司' })).toEqual({
      title: '编辑：甲公司',
      crumb: '编辑',
    })
  })
})

describe('plainRecordTitle（编辑页标题用的记录名）', () => {
  const m = { objects: { customer: { title: '客户', titleField: 'name', schema: { type: 'object' as const } } } }
  it('取标题字段的文字；没有标题字段或值为空时为空串', () => {
    expect(plainRecordTitle(m, 'customer', { name: '甲公司' })).toBe('甲公司')
    expect(plainRecordTitle(m, 'customer', { name: 12 })).toBe('12')
    expect(plainRecordTitle(m, 'customer', { name: null })).toBe('')
    expect(plainRecordTitle(m, 'other', { name: '甲' })).toBe('')
  })
})
