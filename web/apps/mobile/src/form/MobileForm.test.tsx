import { createAjv } from '@zeokeel/jsonforms-antd'
import type { ObjectSchema } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileForm } from './MobileForm.tsx'

const schema: ObjectSchema = {
  type: 'object',
  required: ['name'],
  properties: {
    name: { type: 'string', title: '名称' },
    stage: {
      type: 'string',
      title: '阶段',
      oneOf: [
        { const: 'a', title: '甲阶段' },
        { const: 'b', title: '乙阶段' },
      ],
    },
    body: { type: 'string', title: '正文', 'x-zeokeel-type': 'richtext' },
    vip: { type: 'boolean', title: 'VIP' },
    secret: { type: 'string', title: '机密' },
    owner: { type: 'string', format: 'uuid', title: '负责人', 'x-zeokeel-type': 'user' },
  },
}
const ui = {
  type: 'VerticalLayout',
  elements: [
    { type: 'Control', scope: '#/properties/name' },
    { type: 'Control', scope: '#/properties/stage' },
    { type: 'Control', scope: '#/properties/body' },
    { type: 'Control', scope: '#/properties/vip' },
    {
      type: 'Control',
      scope: '#/properties/secret',
      rule: { effect: 'SHOW', condition: { scope: '#/properties/vip', schema: { const: true } } },
    },
    { type: 'Control', scope: '#/properties/owner' },
  ],
}

describe('MobileForm', () => {
  const ajv = createAjv()
  it('输入框与标签关联（a11y）：label for 指向控件 id；开关、多选按 aria-label 命名', async () => {
    const html = await renderHtml(
      <MobileForm schema={schema} uischema={ui} data={{}} ajv={ajv} object="deal" onChange={() => {}} />,
    )
    const forName = /<label[^>]*for="([^"]+)"[^>]*>名称/.exec(html)?.[1]
    expect(forName, html).toBeTruthy()
    expect(html).toMatch(new RegExp(`<input[^>]*id="${forName}"`))
    const forStage = /<label[^>]*for="([^"]+)"[^>]*>阶段/.exec(html)?.[1]
    expect(html).toMatch(new RegExp(`<button[^>]*id="${forStage}"`))
    expect(html).toMatch(/aria-label="VIP"/)
  })

  it('渲染控件、必填标记、富文本提示；规则隐藏的字段不渲染', async () => {
    const html = await renderHtml(
      <MobileForm
        schema={schema}
        uischema={ui}
        data={{ stage: 'b', owner: 'u1' }}
        labels={{ owner: [{ value: 'u1', label: '张三' }] }}
        ajv={ajv}
        object="deal"
        onChange={() => {}}
      />,
    )
    expect(html).toContain('名称')
    expect(html).toContain('乙阶段')
    expect(html).toContain('该字段请在桌面端编辑')
    expect(html).toContain('张三')
    expect(html).not.toContain('机密')
    expect(html).toContain('data-field="name"')
  })

  it('必填字段（含选择器、长文本等各类控件）标签带 * 标记，非必填不带', async () => {
    const req: ObjectSchema = { ...schema, required: ['name', 'owner', 'body'] }
    const html = await renderHtml(
      <MobileForm schema={req} uischema={ui} data={{}} ajv={ajv} object="deal" onChange={() => {}} />,
    )
    const marks = (field: string) => {
      const start = html.indexOf(`data-field="${field}"`)
      const end = html.indexOf('data-field=', start + 1)
      return html.slice(start, end < 0 ? undefined : end).includes('adm-form-item-required-asterisk')
    }
    expect(marks('name')).toBe(true)
    expect(marks('owner')).toBe(true)
    expect(marks('body')).toBe(true)
    expect(marks('stage')).toBe(false)
  })

  it('showErrors 时字段下方显示错误，顶部汇总（含后端错误）', async () => {
    const html = await renderHtml(
      <MobileForm
        schema={schema}
        uischema={ui}
        data={{}}
        ajv={ajv}
        object="deal"
        showErrors
        errors={[{ instancePath: '', message: '总额<b>不符</b>', keyword: 'server', schemaPath: '', params: {} }]}
        onChange={() => {}}
      />,
    )
    expect(html).toContain('请修正以下问题')
    expect(html).toContain('总额&lt;b&gt;不符&lt;/b&gt;')
    expect(html).toMatch(/data-error="name"/)
    // ajv 错误使用界面语言（第 12.7 节）
    expect(html).toContain('名称：必填')
    expect(html).not.toContain('must have required property')
  })

  it('错误汇总的每一项是指向字段的锚点（点击滚动并聚焦该字段）；对象级错误不是链接', async () => {
    const html = await renderHtml(
      <MobileForm
        schema={schema}
        uischema={ui}
        data={{}}
        ajv={ajv}
        object="deal"
        showErrors
        errors={[{ instancePath: '', message: '整体不通过', keyword: 'server', schemaPath: '', params: {} }]}
        onChange={() => {}}
      />,
    )
    expect(html).toMatch(/<a[^>]*data-target="name"[^>]*>名称：必填<\/a>/)
    expect(html).not.toMatch(/<a[^>]*>整体不通过/)
  })

  it('不显示错误时不渲染汇总', async () => {
    const html = await renderHtml(
      <MobileForm schema={schema} uischema={ui} data={{}} ajv={ajv} object="deal" onChange={() => {}} />,
    )
    expect(html).not.toContain('请修正以下问题')
  })

  it('页签：显示错误时页签标题带错误字段数；所有页签都渲染（便于聚焦其他页签里的错误字段）', async () => {
    const tabs = {
      type: 'Categorization',
      elements: [
        { type: 'Category', label: '基本', elements: [{ type: 'Control', scope: '#/properties/stage' }] },
        { type: 'Category', label: '其他', elements: [{ type: 'Control', scope: '#/properties/name' }] },
      ],
    }
    const html = await renderHtml(
      <MobileForm schema={schema} uischema={tabs} data={{}} ajv={ajv} object="deal" showErrors onChange={() => {}} />,
    )
    expect(html).toMatch(/其他<span[^>]*data-role="tab-errors"[^>]*>1<\/span>/)
    expect(html).not.toMatch(/基本<span[^>]*data-role="tab-errors"/)
    expect(html).toContain('data-field="name"')
  })
})

describe('MobileForm：组成明细（ADR-060）', () => {
  const ajv = createAjv()
  const lines: ObjectSchema = {
    type: 'object',
    properties: {
      title: { type: 'string', title: '标题' },
      lines: {
        type: 'array',
        title: '申请明细',
        items: {
          type: 'object',
          properties: {
            item: { type: 'string', title: '物品' },
            qty: { type: 'number', title: '数量' },
            amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money' },
          },
        },
        'x-zeokeel-composition': { name: 'lines', titleField: 'item', maxItems: 5, totals: ['amount'] },
      },
    },
  }
  const ui = { type: 'VerticalLayout', elements: [{ type: 'Control', scope: '#/properties/lines' }] }
  it('明细为卡片：行号、标题、关键字段、合计与添加按钮；行错误在卡片上提示', async () => {
    const raw = await renderHtml(
      <MobileForm
        schema={lines}
        uischema={ui}
        data={{
          lines: [
            { id: 'l1', item: '螺丝', qty: 2, amount: '10.00' },
            { _key: 'n', item: '螺母', qty: 0, amount: '0.50' },
          ],
        }}
        ajv={ajv}
        object="pr"
        showErrors
        errors={[{ instancePath: '/lines/1/qty', message: '数量须大于 0', keyword: 'x', schemaPath: '', params: {} }]}
        onChange={() => {}}
      />,
    )
    const html = raw.replaceAll('<!-- -->', '')
    expect(html).toContain('data-line-card="0"')
    expect(html).toContain('第 1 行 · 螺丝')
    expect(html).toContain('数量：2')
    expect(html).toContain('data-line-error="1"')
    expect(html).toContain('data-lines-total')
    expect(html).toContain('10.50')
    expect(html).toContain('data-action="add-row"')
    // 错误汇总写明第几行哪个字段
    expect(html).toContain('申请明细 第 2 行 数量：数量须大于 0')
  })
})
