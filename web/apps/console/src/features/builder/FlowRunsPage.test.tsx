import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { FlowRunDetailView, FlowRunsTableView } from './FlowRunsPage.tsx'

const titles = new Map([['win_notify', '赢单通知']])

describe('运行记录视图（ADR-124）', () => {
  it('列表：流程显示名、状态、当前步骤；运行中可取消，已完成不可取消', async () => {
    const html = await renderHtml(
      <FlowRunsTableView
        items={[
          {
            id: 'i1',
            workflow: 'win_notify',
            status: 'waiting',
            position: 'wait_approval',
            startedAt: '2026-12-01T00:00:00Z',
          },
          { id: 'i2', workflow: 'other', status: 'completed', position: 'done', startedAt: '2026-12-01T00:00:00Z' },
        ]}
        titles={titles}
        canCancel
        onView={() => {}}
        onCancel={() => {}}
      />,
    )
    expect(html).toContain('赢单通知')
    expect(html).toContain('other')
    expect(html).toContain('等待中')
    expect(html).toContain('已完成')
    expect(html).toContain('wait_approval')
    expect(html.match(/data-action="cancel-run"/g)?.length).toBe(1)
  })

  it('没有取消权限时不显示取消', async () => {
    const html = await renderHtml(
      <FlowRunsTableView
        items={[{ id: 'i1', workflow: 'win_notify', status: 'running' }]}
        titles={titles}
        canCancel={false}
        onView={() => {}}
        onCancel={() => {}}
      />,
    )
    expect(html).not.toContain('data-action="cancel-run"')
  })

  it('详情：出错原因、等待条件与步骤记录', async () => {
    const html = await renderHtml(
      <FlowRunDetailView
        data={{
          instance: {
            id: 'i1',
            workflow: 'win_notify',
            status: 'faulted',
            position: 'call_erp',
            error: { code: 'unavailable', message: 'ERP 无响应' },
            waitingFor: { event: 'record.updated' },
            input: { id: 'r1' },
            startedAt: '2026-12-01T00:00:00Z',
          },
          steps: [
            { seq: 1, position: 'notify', status: 'completed', startedAt: '2026-12-01T00:00:00Z' },
            {
              seq: 2,
              position: 'call_erp',
              status: 'failed',
              startedAt: '2026-12-01T00:00:01Z',
              error: { message: '连接被拒绝' },
            },
          ],
        }}
        titles={titles}
      />,
      'zh-CN',
    )
    expect(html).toContain('ERP 无响应')
    expect(html).toContain('record.updated')
    expect(html).toContain('notify')
    expect(html).toContain('连接被拒绝')
    expect(html).toContain('出错')
  })

  it('英文', async () => {
    const html = await renderHtml(
      <FlowRunsTableView items={[]} titles={titles} canCancel onView={() => {}} onCancel={() => {}} />,
      'en-US',
    )
    expect(html).toContain('No runs yet')
  })
})
