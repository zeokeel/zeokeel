import type { UiManifest } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import {
  conversionLabelField,
  footerLayout,
  mobileSections,
  recordActions,
  recordTransitions,
  relatedLine,
  sectionFields,
  sheetItems,
} from './model.ts'

const m: UiManifest = {
  objects: {
    deal: {
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称' },
          stage: { type: 'string', title: '阶段' },
          att: { type: 'string', format: 'uuid', title: '附件', 'x-zeokeel-type': 'file' },
        },
      },
      relations: { items: { object: 'item', field: 'deal', title: '明细' } },
      history: true,
      stateMachine: {
        field: 'stage',
        transitions: [
          { name: 'win', from: ['open'], to: 'won' },
          { name: 'lose', from: ['*'], to: 'lost' },
          { name: 'reopen', from: ['won', 'lost'], to: 'open' },
        ],
      },
    },
  },
}

describe('mobileSections', () => {
  it('自动生成：字段 + 关联 + 历史 + 附件 + 审批，末尾追加评论（ADR-117，与桌面端相同）', () => {
    expect(mobileSections(m, 'deal').map((s) => s.type)).toEqual([
      'fields',
      'related',
      'history',
      'files',
      'approvals',
      'comments',
    ])
  })
  it('detail View 的区块按原顺序保留；已声明评论时不重复追加', () => {
    const mm: UiManifest = {
      ...m,
      views: {
        d: {
          spec: {
            object: 'deal',
            type: 'detail',
            detail: { sections: [{ type: 'comments' }, { type: 'fields', fields: ['name'] }, { type: 'files' }] },
          },
        },
      },
    }
    expect(mobileSections(mm, 'deal')).toEqual([
      { type: 'comments' },
      { type: 'fields', fields: ['name'] },
      { type: 'files' },
    ])
  })
  it('sectionFields：区块指定字段时只取这些字段', () => {
    expect(
      sectionFields(m.objects.deal?.schema ?? { type: 'object' }, { type: 'fields', fields: ['name'] }).map(
        (f) => f.name,
      ),
    ).toEqual(['name'])
    expect(sectionFields(m.objects.deal?.schema ?? { type: 'object' }, { type: 'fields' })).toHaveLength(3)
  })
})

describe('recordTransitions', () => {
  it('按当前状态与可调用的能力列出流转', () => {
    const caps = new Set(['crm.deal.win', 'crm.deal.lose'])
    expect(recordTransitions('crm', 'deal', m, { stage: 'open' }, caps).map((t) => t.name)).toEqual(['win', 'lose'])
    expect(recordTransitions('crm', 'deal', m, { stage: 'won' }, caps).map((t) => t.name)).toEqual(['lose'])
    expect(recordTransitions('crm', 'deal', m, { stage: 'open' }, undefined)).toEqual([])
    expect(recordTransitions('crm', 'deal', m, {}, caps)).toEqual([])
  })
})

describe('relatedLine（关联记录的标题与摘要，不显示 ID）', () => {
  const rm: UiManifest = {
    objects: {
      repair: {
        titleField: 'asset',
        schema: {
          type: 'object',
          properties: {
            asset: { type: 'string', format: 'uuid', title: '设备', 'x-zeokeel-ref': { object: 'asset' } },
            parent: { type: 'string', format: 'uuid', title: '工单', 'x-zeokeel-ref': { object: 'wo' } },
            cost: { type: 'integer', title: '费用' },
            note: { type: 'string', title: '说明' },
          },
        },
      },
    },
  }
  const fmt = { locale: 'zh-CN', timeZone: 'UTC', yes: '是', no: '否' }
  it('标题字段是引用时显示被引用记录的标题；摘要取其余非空列（不含指回父记录的列）', () => {
    const line = relatedLine(
      rm,
      'repair',
      'parent',
      { id: 'r1', asset: { id: 'a1', title: '空压机' }, cost: 1200, note: '' },
      fmt,
    )
    expect(line.title).toBe('空压机')
    expect(line.description).toBe('费用 1,200')
  })
  it('没有标题时取第一个非空文本列，最后才用 ID', () => {
    expect(relatedLine(rm, 'repair', 'parent', { id: 'r1', note: '换滤芯' }, fmt).title).toBe('换滤芯')
    expect(relatedLine(rm, 'repair', 'parent', { id: 'r1' }, fmt).title).toBe('r1')
  })
})

describe('recordActions / sheetItems（移动端详情页的动作，ADR-050）', () => {
  const ma: UiManifest = {
    ...m,
    actions: {
      claim: { title: '领取', object: 'deal', kind: 'mutation', risk: 'low', confirm: 'none', bulk: true },
      other: { title: '其他', object: 'item', kind: 'mutation', risk: 'low', confirm: 'none', bulk: false },
    },
  }
  it('只列出本对象的动作；详情视图给出 actions 时按其限定', () => {
    expect(recordActions(ma, 'deal').map((a) => a.name)).toEqual(['claim'])
    const withView: UiManifest = {
      ...ma,
      views: { d: { spec: { object: 'deal', type: 'detail', actions: ['win'] } } },
    }
    expect(recordActions(withView, 'deal')).toEqual([])
  })
  it('操作面板：流转在前、动作在后，键区分两者', () => {
    const items = sheetItems([{ name: 'win', title: '赢单', from: ['a'], to: 'b' }], recordActions(ma, 'deal'))
    expect(items).toEqual([
      { key: 'transition:win', text: '赢单' },
      { key: 'action:claim', text: '领取' },
    ])
  })
  it('记录操作排在流转与动作之后，删除为危险样式（ADR-115、116）', () => {
    const items = sheetItems([], recordActions(ma, 'deal'), [
      { key: 'op:assign', text: '更换负责人' },
      { key: 'op:delete', text: '删除', danger: true },
    ])
    expect(items).toEqual([
      { key: 'action:claim', text: '领取' },
      { key: 'op:assign', text: '更换负责人' },
      { key: 'op:delete', text: '删除', danger: true },
    ])
  })
})

describe('conversionLabelField：转换弹层中明细的显示字段（ADR-118，同桌面端）', () => {
  const mc = {
    objects: {
      pr: {
        schema: { type: 'object', properties: {} },
        compositions: [{ name: 'lines', object: 'line', fk: 'pr' }],
      },
      line: {
        titleField: 'product',
        schema: {
          type: 'object',
          properties: {
            memo: { type: 'string', title: '备注' },
            product: { type: 'string', format: 'uuid', title: '物品', 'x-zeokeel-ref': { object: 'product' } },
          },
        },
      },
      line2: { schema: { type: 'object', properties: { memo: { type: 'string', title: '备注' } } } },
    },
  } as unknown as UiManifest
  const act = (from: string) =>
    ({ name: 'to_po', title: '生成', object: 'pr', kind: 'conversion', lines: { from, to: 'lines' } }) as never
  it('明细对象的标题字段', () => {
    expect(conversionLabelField(mc, act('lines'))?.name).toBe('product')
  })
  it('没有标题字段时取第一个文本字段；找不到组成关系时为 undefined', () => {
    const m2 = structuredClone(mc) as UiManifest & { objects: Record<string, { compositions?: unknown }> }
    ;(m2.objects.pr as { compositions: unknown }).compositions = [{ name: 'lines', object: 'line2', fk: 'pr' }]
    expect(conversionLabelField(m2, act('lines'))?.name).toBe('memo')
    expect(conversionLabelField(mc, act('nope'))).toBeUndefined()
  })
})

describe('footerLayout（详情底栏主次，ADR-145）', () => {
  const tr = { key: 'transition:win', text: '赢单' }
  const act = { key: 'action:claim', text: '领取' }
  const del = { key: 'op:delete', text: '删除', danger: true }
  it('可编辑时 "编辑" 是主按钮，其余全部进 "更多"', () => {
    expect(footerLayout(true, [tr, act, del])).toEqual({ primary: 'edit', rest: [tr, act, del] })
    expect(footerLayout(true, [])).toEqual({ primary: 'edit', rest: [] })
  })
  it('不可编辑时第一个可用的状态流转是主按钮', () => {
    expect(footerLayout(false, [tr, act, del])).toEqual({ primary: tr, rest: [act, del] })
    expect(footerLayout(false, [{ ...tr, disabled: true }, act])).toEqual({
      primary: undefined,
      rest: [{ ...tr, disabled: true }, act],
    })
  })
  it('没有流转时不设主按钮（动作与记录操作不抢主位）', () => {
    expect(footerLayout(false, [act, del])).toEqual({ primary: undefined, rest: [act, del] })
    expect(footerLayout(false, [])).toEqual({ primary: undefined, rest: [] })
  })
})
