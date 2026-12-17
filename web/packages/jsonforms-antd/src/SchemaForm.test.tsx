import { describe, expect, it } from 'vitest'
import { renderForm } from './testing.tsx'

describe('SchemaForm：校验错误使用界面语言（第 12.7 节）', () => {
  it('必填、长度错误显示中文，不显示 ajv 英文', async () => {
    const html = await renderForm({
      schema: {
        type: 'object',
        properties: { name: { type: 'string', title: '名称' }, code: { type: 'string', title: '编码', minLength: 3 } },
        required: ['name'],
      },
      data: { code: 'a' },
    })
    expect(html).toContain('必填')
    expect(html).toContain('至少 3 个字符')
    expect(html).not.toContain('is a required property')
    expect(html).not.toContain('must NOT have')
  })
})
