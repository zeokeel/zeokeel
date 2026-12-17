import { describe, expect, it } from 'vitest'
import { fieldTitle, formConfig, RecordForm, usesWatermarkUser } from './RecordForm.tsx'
import type { ObjectSchema } from './schema.ts'
import { render } from './testing.tsx'

const schema: ObjectSchema = {
  type: 'object',
  required: ['name'],
  properties: { name: { type: 'string', title: '名称' }, reason: { type: 'string', title: '理由' } },
}
const uischema = {
  type: 'VerticalLayout',
  elements: [
    { type: 'Control', scope: '#/properties/name' },
    { type: 'Control', scope: '#/properties/reason' },
  ],
}
const base = {
  schema,
  uischema,
  object: 'thing',
  mode: 'edit' as const,
  data: { name: 'a' },
  onChange: () => {},
  onSubmit: () => {},
}

describe('RecordForm（新建 / 编辑表单，第 12.3.4 节）', () => {
  it('渲染字段与提交按钮', async () => {
    const html = await render(<RecordForm {...base} />)
    expect(html).toContain('名称')
    expect(html).toContain('data-action="submit"')
  })

  it('校验失败：字段下方显示错误，页面顶部汇总', async () => {
    const html = await render(
      <RecordForm
        {...base}
        errors={[
          { instancePath: '/reason', message: '需要理由', keyword: 'server', schemaPath: '', params: {} },
          { instancePath: '', message: '整体不通过', keyword: 'server', schemaPath: '', params: {} },
        ]}
        showErrors
      />,
    )
    expect(html).toContain('data-role="error-summary"')
    expect(html).toContain('理由：需要理由')
    expect(html).toContain('整体不通过')
    expect(html).toContain('role="alert"')
  })

  it('JSON Schema 错误（已本地化）汇总在顶部，不重复交给 JSON Forms', async () => {
    const html = await render(
      <RecordForm
        {...base}
        data={{}}
        schemaErrors={[{ instancePath: '/name', message: '必填', keyword: 'required', schemaPath: '', params: {} }]}
        showErrors
      />,
    )
    expect(html).toContain('data-role="error-summary"')
    expect(html).toContain('名称：必填')
  })

  it('409 冲突：提示并提供“查看最新”和“覆盖”', async () => {
    const html = await render(<RecordForm {...base} conflict onViewLatest={() => {}} onOverwrite={() => {}} />)
    expect(html).toContain('记录已被他人修改')
    expect(html).toContain('data-action="view-latest"')
    expect(html).toContain('data-action="overwrite"')
  })

  it('审批锁定：提示并禁用提交', async () => {
    const html = await render(<RecordForm {...base} locked />)
    expect(html).toContain('记录正在审批中，暂不能修改')
    expect(html).toMatch(/<button[^>]*disabled[^>]*data-action="submit"|<button[^>]*data-action="submit"[^>]*disabled/)
  })

  it('底部固定操作栏：取消在左、提交在右；左侧实时显示未填的必填项数量', async () => {
    const html = await render(<RecordForm {...base} data={{}} onCancel={() => {}} />)
    const footer = html.slice(html.indexOf('data-role="form-footer"'))
    expect(html).toMatch(/<div(?=[^>]*data-role="form-footer")(?=[^>]*position:sticky)(?=[^>]*bottom:0)[^>]*>/)
    expect(footer).toContain('1 项必填未完成')
    expect(footer.indexOf('取 消') >= 0 ? footer.indexOf('取 消') : footer.indexOf('取消')).toBeLessThan(
      footer.indexOf('data-action="submit"'),
    )
  })

  it('必填都已填写时不显示计数', async () => {
    const html = await render(<RecordForm {...base} data={{ name: 'a' }} />)
    expect(html).toContain('data-role="form-footer"')
    expect(html).not.toContain('项必填未完成')
  })

  it('错误汇总吸顶（位于页面顶栏下方），每一项是可点击的锚点，指向对应字段', async () => {
    const html = await render(
      <RecordForm
        {...base}
        data={{}}
        errors={[
          { instancePath: '/reason', message: '需要理由', keyword: 'server', schemaPath: '', params: {} },
          { instancePath: '', message: '整体不通过', keyword: 'server', schemaPath: '', params: {} },
        ]}
        schemaErrors={[{ instancePath: '/name', message: '必填', keyword: 'required', schemaPath: '', params: {} }]}
        showErrors
      />,
    )
    expect(html).toMatch(/<div(?=[^>]*data-role="error-summary")(?=[^>]*position:sticky)[^>]*>/)
    expect(html).toMatch(/<a[^>]*data-target="reason"[^>]*>理由：需要理由<\/a>/)
    expect(html).toMatch(/<a[^>]*data-target="name"[^>]*>名称：必填<\/a>/)
    // 对象级错误没有字段，不是链接
    expect(html).not.toMatch(/<a[^>]*>整体不通过/)
  })
})

describe('fieldTitle：错误汇总中的字段名', () => {
  const lineSchema: ObjectSchema = {
    type: 'object',
    properties: {
      name: { type: 'string', title: '名称' },
      lines: {
        type: 'array',
        title: '申请明细',
        items: { type: 'object', properties: { qty: { type: 'number', title: '数量' } } },
      },
    },
  }
  it('普通字段与明细中的字段', () => {
    expect(fieldTitle(lineSchema, '/name')).toBe('名称')
    expect(fieldTitle(lineSchema, '/lines/2/qty', (n) => `第 ${n} 行`)).toBe('申请明细 第 3 行 数量')
    expect(fieldTitle(lineSchema, '/lines')).toBe('申请明细')
    expect(fieldTitle(lineSchema, '')).toBeUndefined()
  })
})

describe('拍照水印中的用户名（ADR-098）', () => {
  it('formConfig 带上 device（用户名与时区）', () => {
    expect(
      formConfig({ object: 'visit', mode: 'create', device: { user: '张三', timeZone: 'Asia/Shanghai' } }),
    ).toEqual({
      object: 'visit',
      mode: 'create',
      device: { user: '张三', timeZone: 'Asia/Shanghai' },
    })
    expect(formConfig({ object: 'visit', mode: 'edit' })).toEqual({ object: 'visit', mode: 'edit' })
  })
  it('usesWatermarkUser：只有水印含 user 的拍照字段才需要当前用户', () => {
    const cam = (wm?: string[]) =>
      ({
        type: 'object',
        properties: {
          photo: {
            type: 'string',
            'x-zeokeel-type': 'file',
            'x-zeokeel-ui': { widget: 'camera', ...(wm ? { watermark: wm } : {}) },
          },
        },
      }) as unknown as ObjectSchema
    expect(usesWatermarkUser(cam(['time', 'user']))).toBe(true)
    expect(usesWatermarkUser(cam(['time']))).toBe(false)
    expect(usesWatermarkUser(cam())).toBe(false)
  })
})
