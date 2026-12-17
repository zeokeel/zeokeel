import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import type { McpAppConfig } from './config.ts'
import { McpAppView } from './McpApp.tsx'
import { addMcpAppMessages } from './messages.ts'
import { initialState } from './state.ts'

async function render(node: ReactNode, lng = 'zh-CN') {
  const i18n = await createI18n(lng)
  addMcpAppMessages(i18n)
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <App>{node}</App>
    </I18nextProvider>,
  )
}

const form: McpAppConfig = {
  app: 'crm',
  tool: 'customer_create',
  capability: 'crm.customer.create',
  title: '新建客户',
  kind: 'form',
  inputSchema: {
    type: 'object',
    required: ['name'],
    properties: { name: { type: 'string', title: '客户名称' }, idempotency_key: { type: 'string', title: '幂等键' } },
  },
}
const approval: McpAppConfig = {
  ...form,
  tool: 'approval_decide',
  capability: 'crm.approval.decide',
  title: '审批',
  kind: 'approval',
  inputSchema: {
    type: 'object',
    properties: { taskId: { type: 'string' }, decision: { type: 'string' }, comment: { type: 'string' } },
  },
}
const noop = () => {}

describe('MCP Apps 页面（第 12.8 节）', () => {
  it('表单：按工具输入 Schema 渲染字段与提交按钮', async () => {
    const html = await render(<McpAppView config={form} state={initialState()} onChange={noop} onSubmit={noop} />)
    expect(html).toContain('新建客户')
    expect(html).toContain('客户名称')
    expect(html).not.toContain('幂等键')
    expect(html).toContain('data-action="submit"')
    expect(html).toMatch(/提\s?交/)
  })

  it('结果：成功显示文本，失败显示错误；结果按纯文本显示', async () => {
    const ok = await render(
      <McpAppView
        config={form}
        state={{ ...initialState(), result: { ok: true, text: '已创建 <b>A</b>' } }}
        onChange={noop}
        onSubmit={noop}
      />,
    )
    expect(ok).toContain('已创建 &lt;b&gt;A&lt;/b&gt;')
    const bad = await render(
      <McpAppView
        config={form}
        state={{ ...initialState(), result: { ok: false, text: '缺少名称' } }}
        onChange={noop}
        onSubmit={noop}
      />,
    )
    expect(bad).toContain('缺少名称')
    expect(bad).toContain('ant-alert-error')
  })

  it('审批卡片：有待办 ID 时显示同意、驳回与意见；没有时提示等待', async () => {
    const html = await render(
      <McpAppView
        config={approval}
        state={{ ...initialState(), data: { taskId: 't1' }, hasInput: true }}
        onChange={noop}
        onSubmit={noop}
      />,
    )
    expect(html).toContain('data-action="approve"')
    expect(html).toContain('data-action="reject"')
    // antd 在两个汉字的按钮文字间自动加空格
    expect(html).toMatch(/同\s?意/)
    expect(html).toMatch(/驳\s?回/)
    const waiting = await render(
      <McpAppView config={approval} state={initialState()} onChange={noop} onSubmit={noop} />,
    )
    expect(waiting).not.toContain('data-action="approve"')
    expect(waiting).toContain('等待')
  })

  it('英文界面', async () => {
    const html = await render(
      <McpAppView config={form} state={initialState()} onChange={noop} onSubmit={noop} />,
      'en-US',
    )
    expect(html).toContain('Submit')
  })
})
