import { describe, expect, it } from 'vitest'
import { decideArgs, formSchemaOf, initialData, parseMcpAppConfig, resultView, submitArgs } from './config.ts'

const schema = { type: 'object', properties: { name: { type: 'string' } } }

describe('MCP Apps 页面配置与结果（第 12.8 节）', () => {
  it('parseMcpAppConfig：读取服务端嵌入的配置；缺字段或 kind 非法时报错', () => {
    const cfg = parseMcpAppConfig(
      JSON.stringify({
        app: 'crm',
        tool: 't',
        capability: 'crm.customer.create',
        title: '新建',
        kind: 'form',
        inputSchema: schema,
      }),
    )
    expect(cfg).toEqual({
      app: 'crm',
      tool: 't',
      capability: 'crm.customer.create',
      title: '新建',
      kind: 'form',
      inputSchema: schema,
    })
    expect(() => parseMcpAppConfig('{')).toThrow()
    expect(() =>
      parseMcpAppConfig(JSON.stringify({ app: 'crm', tool: 't', kind: 'other', inputSchema: schema })),
    ).toThrow()
    expect(() => parseMcpAppConfig(JSON.stringify({ app: 'crm', kind: 'form', inputSchema: schema }))).toThrow()
    expect(() => parseMcpAppConfig(JSON.stringify({ app: 'crm', tool: 't', kind: 'form', inputSchema: 1 }))).toThrow()
  })

  it('resultView：成功取结构化结果与文本；isError 时为错误文本', () => {
    expect(resultView({ content: [{ type: 'text', text: '已创建' }], structuredContent: { id: 'r1' } })).toEqual({
      ok: true,
      text: '已创建',
      data: { id: 'r1' },
    })
    expect(
      resultView({
        content: [{ type: 'text', text: 'a' }, { type: 'image' }, { type: 'text', text: 'b' }],
        isError: true,
      }),
    ).toEqual({
      ok: false,
      text: 'a\nb',
    })
  })

  it('initialData：只保留输入 Schema 中声明的属性（工具参数可能含 Schema 外的内容）', () => {
    expect(initialData({ name: 'a', other: 1 }, schema)).toEqual({ name: 'a' })
    expect(initialData(undefined, schema)).toEqual({})
    expect(initialData({ x: 1 }, { type: 'object' })).toEqual({ x: 1 })
  })

  it('decideArgs：审批卡片的提交参数，意见为空时省略', () => {
    expect(decideArgs('t1', 'approve', '  ')).toEqual({ taskId: 't1', decision: 'approve' })
    expect(decideArgs('t1', 'reject', ' 金额不对 ')).toEqual({ taskId: 't1', decision: 'reject', comment: '金额不对' })
  })

  it('幂等键：表单中不显示 idempotency_key；Schema 声明时每次提交生成新的键', () => {
    const s = {
      type: 'object',
      required: ['name'],
      properties: { name: { type: 'string' }, idempotency_key: { type: 'string' } },
    }
    expect(formSchemaOf(s)).toEqual({ type: 'object', required: ['name'], properties: { name: { type: 'string' } } })
    const a = submitArgs({ name: 'a', idempotency_key: 'old' }, s, () => 'k1')
    expect(a).toEqual({ name: 'a', idempotency_key: 'k1' })
    expect(submitArgs({ name: 'a' }, schema, () => 'k1')).toEqual({ name: 'a' })
  })
})
