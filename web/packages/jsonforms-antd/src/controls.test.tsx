import { describe, expect, it } from 'vitest'
import { renderForm } from './testing.tsx'
import type { FieldSchema } from './widgets.ts'

const one = (s: FieldSchema, data: unknown = undefined, extra: Record<string, unknown> = {}) =>
  renderForm({
    schema: { type: 'object', properties: { f: s }, ...extra },
    uischema: { type: 'Control', scope: '#/properties/f' },
    data: data === undefined ? {} : { f: data },
  })

describe('控件选择（第 12.3.3 节：每个控件是 tester + 组件）', () => {
  it.each<[string, FieldSchema]>([
    ['input', { type: 'string' }],
    ['textarea', { type: 'string', 'x-zeokeel-type': 'longtext' }],
    ['richtext', { type: 'string', 'x-zeokeel-type': 'richtext' }],
    ['number', { type: 'integer' }],
    ['number', { type: 'string', 'x-zeokeel-type': 'decimal' }],
    ['money', { type: 'string', 'x-zeokeel-type': 'money' }],
    ['percent', { type: 'number', 'x-zeokeel-type': 'percent' }],
    ['switch', { type: 'boolean' }],
    ['date', { type: 'string', format: 'date' }],
    ['datetime', { type: 'string', format: 'date-time' }],
    ['time', { type: 'string', format: 'time' }],
    ['select', { type: 'string', oneOf: [{ const: 'a', title: 'A' }] }],
    ['multiselect', { type: 'array', 'x-zeokeel-type': 'multienum', items: { type: 'string', enum: ['a'] } }],
    ['user', { type: 'string', format: 'uuid', 'x-zeokeel-type': 'user' }],
    ['multiuser', { type: 'array', 'x-zeokeel-type': 'multiuser', items: { type: 'string', format: 'uuid' } }],
    ['department', { type: 'string', format: 'uuid', 'x-zeokeel-type': 'department' }],
    ['record', { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'other' } }],
    ['multirecord', { type: 'array', 'x-zeokeel-type': 'multiref', 'x-zeokeel-ref': { object: 'other' } }],
    ['upload', { type: 'string', format: 'uuid', 'x-zeokeel-type': 'file' }],
    ['multiupload', { type: 'array', 'x-zeokeel-type': 'multifile', items: { type: 'string', format: 'uuid' } }],
    ['email', { type: 'string', format: 'email' }],
    ['phone', { type: 'string', 'x-zeokeel-type': 'phone' }],
    ['url', { type: 'string', format: 'uri' }],
    ['json', { type: 'object' }],
    ['readonly', { type: 'string', 'x-zeokeel-type': 'autonumber', readOnly: true }],
    ['textarea', { type: 'string', 'x-zeokeel-ui': { widget: 'textarea' } }],
  ])('%s ← %j', async (widget, s) => {
    const html = await one({ title: '字段', ...s })
    expect(html).toContain(`data-widget="${widget}"`)
  })
})

describe('基础控件', () => {
  it('标签、必填标记、当前值', async () => {
    const html = await renderForm({
      schema: { type: 'object', properties: { f: { type: 'string', title: '名称' } }, required: ['f'] },
      uischema: { type: 'Control', scope: '#/properties/f' },
      data: { f: '甲' },
    })
    expect(html).toContain('名称')
    expect(html).toContain('ant-form-item-required')
    expect(html).toContain('value="甲"')
  })

  it('控件外壳带 data-field（字段路径），供错误汇总定位并聚焦字段', async () => {
    const html = await one({ type: 'string', title: '名称' }, '甲')
    expect(html).toContain('data-field="f"')
  })

  it('枚举显示选项标题', async () => {
    const html = await one({ type: 'string', title: '阶段', oneOf: [{ const: 'won', title: '赢单' }] }, 'won')
    expect(html).toContain('赢单')
  })

  it('金额按十进制字符串显示，不经过 float64', async () => {
    const html = await one({ type: 'string', 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 }, '12345678901234567.50')
    expect(html).toContain('value="12345678901234567.50"')
  })

  it('百分比按百分数显示', async () => {
    const html = await one({ type: 'number', 'x-zeokeel-type': 'percent' }, 0.07)
    expect(html).toContain('value="7"')
    expect(html).toContain('%')
  })

  it('布尔为开关', async () => {
    const html = await one({ type: 'boolean', title: '重点' }, true)
    expect(html).toContain('aria-checked="true"')
  })

  it('JSON 字段显示格式化文本', async () => {
    const html = await one({ type: 'object', title: '扩展' }, { a: 1 })
    expect(html).toContain('&quot;a&quot;: 1')
  })

  it('富文本载入前清洗', async () => {
    const html = await one({ type: 'string', 'x-zeokeel-type': 'richtext' }, '<p>x</p><img src=x onerror=alert(1)>')
    expect(html).toContain('<p>x</p>')
    expect(html).not.toContain('onerror')
  })

  it('自动编号只读：未生成时显示提示', async () => {
    const html = await one({ type: 'string', 'x-zeokeel-type': 'autonumber', readOnly: true })
    expect(html).toContain('保存后自动生成')
    const html2 = await one({ type: 'string', 'x-zeokeel-type': 'autonumber', readOnly: true }, 'OPP-2026-000001')
    expect(html2).toContain('OPP-2026-000001')
  })

  it('x-zeokeel-ui 的 placeholder 与 help', async () => {
    const html = await one({ type: 'string', 'x-zeokeel-ui': { placeholder: '请输入全称', help: '与营业执照一致' } })
    expect(html).toContain('placeholder="请输入全称"')
    expect(html).toContain('与营业执照一致')
  })
})

describe('平台控件', () => {
  it('人员、记录选择显示 config.labels 中的显示名', async () => {
    const html = await renderForm({
      schema: {
        type: 'object',
        properties: {
          owner: { type: 'string', format: 'uuid', 'x-zeokeel-type': 'user', title: '负责人' },
          customer: { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'other' }, title: '客户' },
        },
      },
      uischema: {
        type: 'VerticalLayout',
        elements: [
          { type: 'Control', scope: '#/properties/owner' },
          { type: 'Control', scope: '#/properties/customer' },
        ],
      },
      data: { owner: 'u1', customer: 'c1' },
      config: {
        object: 'thing',
        mode: 'edit',
        labels: { owner: [{ value: 'u1', label: '张三' }], customer: [{ value: 'c1', label: '甲公司' }] },
      },
    })
    expect(html).toContain('张三')
    expect(html).toContain('甲公司')
  })

  it('附件显示文件名', async () => {
    const html = await renderForm({
      schema: { type: 'object', properties: { f: { type: 'string', format: 'uuid', 'x-zeokeel-type': 'file' } } },
      uischema: { type: 'Control', scope: '#/properties/f' },
      data: { f: 'file1' },
      config: { object: 'thing', mode: 'edit', labels: { f: [{ value: 'file1', label: '合同.pdf' }] } },
    })
    expect(html).toContain('合同.pdf')
  })
})

describe('状态：只读、禁用、错误提示', () => {
  it('readOnly 字段渲染为禁用', async () => {
    const html = await one({ type: 'string', readOnly: true }, 'x')
    expect(html).toMatch(/<input[^>]*disabled/)
  })

  it('整个表单只读', async () => {
    const html = await renderForm({
      schema: { type: 'object', properties: { f: { type: 'string' } } },
      uischema: { type: 'Control', scope: '#/properties/f' },
      data: { f: 'x' },
      readonly: true,
    })
    expect(html).toMatch(/<input[^>]*disabled/)
  })

  it('显示 JSON Schema 校验错误', async () => {
    const html = await renderForm({
      schema: { type: 'object', properties: { f: { type: 'string', minLength: 3 } } },
      uischema: { type: 'Control', scope: '#/properties/f' },
      data: { f: 'x' },
      validationMode: 'ValidateAndShow',
    })
    expect(html).toContain('ant-form-item-has-error')
    expect(html).toContain('role="alert"')
  })

  it('显示后端 fieldErrors（additionalErrors）', async () => {
    const html = await renderForm({
      schema: { type: 'object', properties: { f: { type: 'string' } } },
      uischema: { type: 'Control', scope: '#/properties/f' },
      data: { f: 'x' },
      additionalErrors: [{ instancePath: '/f', message: '名称已存在', keyword: 'server', schemaPath: '', params: {} }],
    })
    expect(html).toContain('名称已存在')
  })

  it('NoValidation 时不显示 schema 错误', async () => {
    const html = await renderForm({
      schema: { type: 'object', properties: { f: { type: 'string', minLength: 3 } } },
      uischema: { type: 'Control', scope: '#/properties/f' },
      data: { f: 'x' },
      validationMode: 'ValidateAndHide',
    })
    expect(html).not.toContain('ant-form-item-has-error')
  })
})
