import { describe, expect, it } from 'vitest'
import { renderHtml } from '../shared/testing.tsx'
import { BELL_TIMEOUT_MS, BellListState } from './NotificationBell.tsx'

// issue #1：网络中断时通知列表请求一直挂起，弹层只有骨架屏；现在超时后显示错误与 "重试"。
describe('通知弹层的加载状态', () => {
  it('加载中显示骨架屏', async () => {
    const html = await renderHtml(<BellListState loading error={undefined} onRetry={() => {}} />)
    expect(html).toContain('ant-skeleton')
    expect(html).not.toContain('data-action="notification-retry"')
  })
  it('失败或超时显示原因与重试按钮', async () => {
    const html = await renderHtml(
      <BellListState loading={false} error={new Error('请求超时，请检查网络后重试')} onRetry={() => {}} />,
    )
    expect(html).toContain('通知加载失败')
    expect(html).toContain('请求超时，请检查网络后重试')
    expect(html).toContain('data-action="notification-retry"')
    expect(html).toContain('重试')
  })
  it('请求有超时上限', () => {
    expect(BELL_TIMEOUT_MS).toBeGreaterThan(0)
    expect(BELL_TIMEOUT_MS).toBeLessThanOrEqual(20_000)
  })
})
