import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AdminOverviewView } from './AdminHome.tsx'

describe('管理概览视图（ADR-487）', () => {
  it('列出需要处理的事项与去处理入口，显示关键数字', async () => {
    const html = await renderHtml(
      <AdminOverviewView
        loading={false}
        numbers={{ appsLive: 2, appsTotal: 3, tokensToday: 1234 }}
        attention={[
          {
            key: 'readiness.price',
            tone: 'warning',
            href: '/admin/models/billing?tab=prices&model=qwen',
            readiness: { item: 'price', status: 'warn' },
            models: 'qwen',
          },
          { key: 'apps.ownerless', tone: 'warning', href: '/admin/apps?view=list', count: 2 },
          { key: 'check.disk_space', tone: 'error', href: '/admin/system', title: '磁盘空间', text: '剩余 8%' },
        ]}
      />,
    )
    expect(html).toContain('需要处理')
    expect(html).toContain('qwen 还没有价目')
    expect(html).toContain('2 个应用没有负责人')
    expect(html).toContain('磁盘空间')
    expect(html).toContain('剩余 8%')
    expect(html).toContain('href="/admin/apps?view=list"')
    expect(html).toContain('已上线应用')
    expect(html).toContain('1,234')
    expect(html).not.toContain('进行中的助理任务')
  })

  it('就绪项带原因时一并显示（浏览器插件不可用，ADR-550）', async () => {
    const html = await renderHtml(
      <AdminOverviewView
        loading={false}
        numbers={{}}
        attention={[
          {
            key: 'readiness.browser',
            tone: 'warning',
            href: '/admin/browser',
            readiness: { item: 'browser', status: 'warn' },
            reason: '站点地址是 http',
          },
        ]}
      />,
    )
    expect(html).toContain('暂时不可用：站点地址是 http')
    expect(html).not.toContain('{{reason}}')
  })

  it('没有待办时说明一切正常', async () => {
    const html = await renderHtml(<AdminOverviewView loading={false} numbers={{}} attention={[]} />)
    expect(html).toContain('没有需要处理的事项')
  })
})
