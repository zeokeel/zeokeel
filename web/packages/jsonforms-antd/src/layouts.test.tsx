import { describe, expect, it } from 'vitest'
import { renderForm } from './testing.tsx'

const schema = {
  type: 'object',
  properties: { a: { type: 'string', title: '甲字段' }, b: { type: 'string', title: '乙字段' } },
}

describe('布局（VerticalLayout、HorizontalLayout、Group、Categorization、Label）', () => {
  it('Group 显示标题与子元素', async () => {
    const html = await renderForm({
      schema,
      uischema: {
        type: 'Group',
        label: '基本信息',
        elements: [{ type: 'Control', scope: '#/properties/a' }],
      } as never,
    })
    expect(html).toContain('基本信息')
    expect(html).toContain('甲字段')
  })

  it('Group 是带标题的分节，不是卡片（表单外层已是卡片，避免卡里套卡，ADR-140）', async () => {
    const html = await renderForm({
      schema,
      uischema: {
        type: 'Group',
        label: '基本信息',
        elements: [{ type: 'Control', scope: '#/properties/a' }],
      } as never,
    })
    expect(html).toMatch(/<section[^>]*data-layout="group"/)
    expect(html).toMatch(/<h3[^>]*>基本信息<\/h3>/)
    expect(html).not.toContain('ant-card')
  })

  it('HorizontalLayout 横向排列', async () => {
    const html = await renderForm({
      schema,
      uischema: {
        type: 'HorizontalLayout',
        elements: [
          { type: 'Control', scope: '#/properties/a' },
          { type: 'Control', scope: '#/properties/b' },
        ],
      } as never,
    })
    expect(html).toContain('data-layout="horizontal"')
    expect(html).toContain('乙字段')
  })

  it('Categorization 渲染为标签页', async () => {
    const html = await renderForm({
      schema,
      uischema: {
        type: 'Categorization',
        elements: [
          { type: 'Category', label: '第一页', elements: [{ type: 'Control', scope: '#/properties/a' }] },
          { type: 'Category', label: '第二页', elements: [{ type: 'Control', scope: '#/properties/b' }] },
        ],
      } as never,
    })
    expect(html).toContain('ant-tabs')
    expect(html).toContain('第一页')
    expect(html).toContain('第二页')
  })

  it('Categorization：显示校验错误时页签标出错误数；所有页签都渲染（便于定位并聚焦错误字段）', async () => {
    const cat = {
      type: 'Categorization',
      elements: [
        { type: 'Category', label: '基本', elements: [{ type: 'Control', scope: '#/properties/a' }] },
        {
          type: 'Category',
          label: '其他',
          elements: [
            { type: 'Control', scope: '#/properties/b' },
            { type: 'Control', scope: '#/properties/c' },
          ],
        },
      ],
    } as never
    const s = {
      type: 'object',
      required: ['a', 'b'],
      properties: {
        a: { type: 'string', title: '甲' },
        b: { type: 'string', title: '乙' },
        c: { type: 'integer', title: '丙', minimum: 0 },
      },
    }
    const shown = await renderForm({
      schema: s,
      uischema: cat,
      data: { a: 'x', c: -1 },
      validationMode: 'ValidateAndShow',
    })
    const tab = (label: string) =>
      shown.slice(shown.indexOf(label), shown.indexOf('</div></div>', shown.indexOf(label)))
    expect(tab('其他')).toMatch(/data-role="tab-errors"[^>]*>.*2/)
    expect(tab('基本')).not.toContain('tab-errors')
    // 非当前页签也已渲染（data-field 可被找到）
    expect(shown).toContain('data-field="c"')
    const hidden = await renderForm({ schema: s, uischema: cat, data: {}, validationMode: 'ValidateAndHide' })
    expect(hidden).not.toContain('tab-errors')
  })

  it('Label 显示文本（纯文本）', async () => {
    const html = await renderForm({
      schema,
      uischema: { type: 'VerticalLayout', elements: [{ type: 'Label', text: '<b>说明</b>' }] } as never,
    })
    expect(html).toContain('&lt;b&gt;说明&lt;/b&gt;')
  })

  it('规则隐藏的元素不渲染', async () => {
    const html = await renderForm({
      schema,
      uischema: {
        type: 'VerticalLayout',
        elements: [
          {
            type: 'Control',
            scope: '#/properties/a',
            rule: { effect: 'HIDE', condition: { scope: '#', validate: () => true } },
          },
          { type: 'Control', scope: '#/properties/b' },
        ],
      } as never,
    })
    expect(html).not.toContain('甲字段')
    expect(html).toContain('乙字段')
  })
})
