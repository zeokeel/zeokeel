import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { HomeNotice, NextStepsView, RecentView, TodoStripView } from './HomeSections.tsx'
import { todoTiles } from './homeLogic.ts'

const tiles = (approval: number, cc: number, external: number, assistant: number) =>
  todoTiles(
    { open: approval + cc + external, bySource: { approval, cc, external }, byApp: {} },
    { assistant: { count: assistant }, confirmations: { count: 0 } },
  )

describe('待办大数字条（ADR-441）', () => {
  it('四项大数字各自是链接，直达对应页面', async () => {
    const html = await renderHtml(<TodoStripView tiles={tiles(3, 2, 0, 1)} />)
    expect(html).toContain('data-zk="home-todo"')
    for (const [label, href] of [
      ['待我审批', '/todo?source=approval'],
      ['抄送我的', '/todo?source=cc'],
      ['外部系统', '/todo?source=external'],
      ['助理等我回复', '/todo'],
    ]) {
      expect(html).toContain(label)
      expect(html).toContain(`href="${href}"`)
    }
    expect(html.match(/data-zk="home-todo-tile"/g)).toHaveLength(4)
    expect(html).toContain('全部待办')
  })
  it('全为 0：一行轻提示，不显示四个大数字', async () => {
    const html = await renderHtml(<TodoStripView tiles={tiles(0, 0, 0, 0)} />)
    expect(html).toContain('data-state="clear"')
    expect(html).toContain('没有待办，都处理完了')
    expect(html).not.toContain('data-zk="home-todo-tile"')
  })
  it('数据未到：占位，不出现 "都处理完了"', async () => {
    const html = await renderHtml(<TodoStripView tiles={undefined} />)
    expect(html).toContain('aria-busy="true"')
    expect(html).not.toContain('都处理完了')
  })
})

describe('下一步建议（ADR-441）', () => {
  it('管理员：配置模型、接入企业应用为链接；构建第一个应用为按钮（切到构建模式）', async () => {
    const html = await renderHtml(
      <NextStepsView steps={['configureAi', 'enterpriseApps', 'firstApp', 'connectors']} onAction={() => {}} />,
    )
    expect(html).toContain('href="/admin/models"')
    expect(html).toContain('href="/admin/login-methods"')
    // "授权外部服务" 按平台外部服务的连接状态计算，链接到外部服务连接页
    expect(html).toContain('href="/me/connections"')
    expect(html).toContain('data-step="firstApp"')
    expect(html).toContain('data-action="home-next-firstApp"')
  })
  it('员工：授权外部服务、试试助理、连接浏览器', async () => {
    const html = await renderHtml(
      <NextStepsView steps={['connectors', 'tryAssistant', 'browser']} onAction={() => {}} />,
    )
    expect(html).toContain('href="/me/connections"')
    expect(html).toContain('href="/me/browser"')
    expect(html).toContain('试试助理')
    expect(html).not.toContain('构建')
  })
  it('没有建议时整块不出现', async () => {
    expect(await renderHtml(<NextStepsView steps={[]} onAction={() => {}} />)).toBe('')
  })
})

describe('最近（ADR-441）', () => {
  it('紧凑文字列表：标题、所属应用；不显示图标；没有记录时不出现', async () => {
    const html = await renderHtml(
      <RecentView
        items={[
          { app: 'crm', env: 'prod', object: 'customer', id: 'c1', title: '华东大客户', at: '2026-12-16T00:00:00Z' },
          { app: 'crm', env: 'test', title: 'crm', at: '2026-12-15T00:00:00Z' },
        ]}
        apps={[{ key: 'crm', name: '客户关系管理' }]}
      />,
    )
    expect(html).toContain('data-zk="home-recent"')
    expect(html).toContain('华东大客户')
    expect(html).toContain('客户关系管理')
    expect(html).toContain('data-zk="env-badge"')
    expect(html).not.toContain('data-zk="app-icon"')
    expect(await renderHtml(<RecentView items={[]} apps={[]} />)).toBe('')
  })
})

describe('助理不可用的说明（ADR-440）', () => {
  it('说明原因', async () => {
    const html = await renderHtml(<HomeNotice reason="not_configured" />)
    expect(html).toContain('data-zk="home-assistant-notice"')
    expect(html).toContain('管理员尚未配置 AI 模型')
    const disabled = await renderHtml(<HomeNotice reason="disabled" />, 'en-US')
    expect(disabled).toContain('turned off')
  })
})
