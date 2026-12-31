import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { QuickCreate } from './QuickCreate.tsx'

const tp = { name: 'crm', title: '客户管理', summary: 's', category: 'sales' }

describe('QuickCreate（第 12.11.2 节）', () => {
  it('配置了 AI（platform.assistant.status.configured）：以 "描述你需要的业务系统" 大输入框为主', async () => {
    const html = await renderHtml(<QuickCreate ai templates={[tp]} loading={false} />)
    expect(html).toContain('textarea')
    expect(html).not.toContain('data-action="configure-ai"')
    // AI 可用时不再把 "从空白分步搭建" 摆在主路径上（ADR-555）
    expect(html).not.toContain('从空白分步搭建')
  })
  it('许愿式描述（ADR-047）：像跟同事交代工作一样的占位示例，下方说明 AI 会搭好什么', async () => {
    const html = await renderHtml(<QuickCreate ai templates={[tp]} loading={false} />)
    expect(html).toContain('想要一个什么样的系统？像跟同事交代工作一样说出来。')
    expect(html).toContain('表单、审批、报表、权限、数据结构都由 AI 搭好，你只需逐项确认')
  })
  it('“开始构建” 不可用时说明原因（先描述你想要的应用）', async () => {
    const html = await renderHtml(<QuickCreate ai templates={[tp]} loading={false} />)
    expect(html).toContain('先描述你想要的应用')
  })
  it('输入框更大（至少 5 行）；模板芯片只有文字，不显示图标（ADR-441）', async () => {
    const html = await renderHtml(
      <QuickCreate ai templates={[{ ...tp, icon: 'TeamOutlined', color: '#f00' }]} loading={false} />,
    )
    expect(html).toContain('rows="5"')
    expect(html).toContain('href="/new?template=crm"')
    expect(html).not.toContain('data-zk="app-icon"')
  })
  it('未配置 AI：从模板开始，并给平台管理员 "去配置 AI 模型" 的入口', async () => {
    const html = await renderHtml(
      <QuickCreate ai={false} templates={[tp]} loading={false} configureHref="/admin/models" />,
    )
    expect(html).not.toContain('textarea')
    expect(html).toContain('data-action="configure-ai"')
    expect(html).toContain('/admin/models')
    expect(html).toContain('href="/new?template=crm"')
    expect(html).not.toContain('data-zk="app-icon"')
    expect(html).not.toContain('data-zk="template-card"')
    // 只有未配置 AI 时才保留手工分步入口（第 14.7 节兜底）
    expect(html).toContain('从空白分步搭建')
  })
})
