import { describe, expect, it } from 'vitest'
import { render } from '../testing.tsx'
import { FormPreview } from './FormPreview.tsx'

const schema = {
  type: 'object',
  required: ['name'],
  properties: {
    name: { type: 'string', title: '商机名称' },
    amount: { type: 'number', title: '金额' },
    secret: { type: 'string', title: '内部备注' },
  },
}

describe('FormPreview（复用 renderer 的表单渲染）', () => {
  it('按 UI Schema 渲染字段；x-zeokeel-cel 规则按空表单求值', async () => {
    const uischema = {
      type: 'VerticalLayout',
      elements: [
        { type: 'Group', label: '基本信息', elements: [{ type: 'Control', scope: '#/properties/name' }] },
        { type: 'Control', scope: '#/properties/amount' },
        {
          type: 'Control',
          scope: '#/properties/secret',
          rule: {
            effect: 'SHOW',
            condition: { type: 'x-zeokeel-cel', expression: 'has(self.amount) && self.amount > 10' },
          },
        },
      ],
    }
    const html = await render(<FormPreview object="deal" schema={schema} uischema={uischema} purpose="create" />)
    expect(html).toContain('data-testid="form-preview"')
    expect(html).toContain('基本信息')
    expect(html).toContain('商机名称')
    expect(html).toContain('金额')
    expect(html).not.toContain('内部备注')
  })

  it('没有 UI Schema 时使用默认布局；规则条件不支持时显示错误', async () => {
    expect(await render(<FormPreview object="deal" schema={schema} purpose="edit" />)).toContain('内部备注')
    const bad = { type: 'Control', scope: '#/properties/name', rule: { effect: 'SHOW', condition: { type: 'nope' } } }
    const html = await render(<FormPreview object="deal" schema={schema} uischema={bad} purpose="edit" />)
    expect(html).toContain('ant-alert-error')
  })
})
