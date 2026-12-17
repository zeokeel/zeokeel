import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { DelegateList } from './DelegatePage.tsx'

const nameOf = (id: string | null | undefined) => ({ u2: '李四' })[id ?? ''] ?? ''
const appName = (k: string) => ({ crm: '客户管理' })[k] ?? k

describe('审批委托列表', () => {
  it('显示受托人、期间、适用应用与状态；生效中的可以转交现有待办', async () => {
    const html = await renderHtml(
      <DelegateList
        now={new Date('2026-12-15T00:00:00Z')}
        items={[
          {
            id: 'd1',
            userId: 'u1',
            delegateId: 'u2',
            startsAt: '2026-12-10T00:00:00Z',
            endsAt: '2026-12-20T00:00:00Z',
            apps: ['crm'],
            reason: '年假',
          },
          {
            id: 'd2',
            userId: 'u1',
            delegateId: 'u2',
            startsAt: '2026-12-01T00:00:00Z',
            endsAt: '2026-12-05T00:00:00Z',
          },
        ]}
        nameOf={nameOf}
        appName={appName}
        onRevoke={() => {}}
        onApply={() => {}}
      />,
    )
    expect(html).toContain('交给 李四')
    expect(html).toContain('客户管理')
    expect(html).toContain('年假')
    expect(html).toContain('生效中')
    expect(html).toContain('已结束')
    expect(html.match(/data-action="delegate-apply"/g)?.length).toBe(1)
    // 撤销收在行内 "更多" 菜单中（ADR-135）
    expect(html.match(/data-action="row-more"/g)?.length).toBe(1)
  })
  it('没有委托时说明用途', async () => {
    const html = await renderHtml(
      <DelegateList items={[]} nameOf={nameOf} appName={appName} onRevoke={() => {}} onApply={() => {}} />,
    )
    expect(html).toContain('还没有设置委托')
  })
})
