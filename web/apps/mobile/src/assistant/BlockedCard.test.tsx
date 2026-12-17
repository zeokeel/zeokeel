import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { BlockedCard, blockedDetailKey } from './BlockedCard.tsx'

const wrap = (qc: QueryClient, node: React.ReactNode) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

describe('移动端阻塞卡：中断的命令重新执行 / 跳过（ADR-199、ADR-218）', () => {
  it('有中断的命令：显示命令与「重新执行 / 跳过 / 停止」，不显示「继续」', async () => {
    const qc = new QueryClient()
    qc.setQueryData(blockedDetailKey('t1'), {
      id: 't1',
      state: 'blocked',
      pendingEffects: [{ turnSeq: 1, callId: 'c1', kind: 'command', command: 'python make_report.py --week' }],
    })
    const html = await renderHtml(wrap(qc, <BlockedCard taskId="t1" active message="命令执行到一半被中断了" />))
    expect(html).toContain('data-zk="m-assistant-blocked"')
    expect(html).toContain('python make_report.py --week')
    expect(html).toContain('data-action="m-effect-rerun"')
    expect(html).toContain('data-action="m-effect-skip"')
    expect(html).toContain('data-action="m-blocked-stop"')
    expect(html).not.toContain('data-action="m-blocked-resume"')
  })

  it('达到单次任务上限（ADR-308）：业务说明 + 「继续」，不弹核对数据的确认', async () => {
    const qc = new QueryClient()
    qc.setQueryData(blockedDetailKey('t3'), { id: 't3', state: 'blocked' })
    const html = await renderHtml(
      wrap(
        qc,
        <BlockedCard
          taskId="t3"
          active
          reason="budget_exhausted"
          message="这个任务步骤较多，已达到单次任务的上限。上面是目前的进展。"
        />,
      ),
    )
    expect(html).toContain('data-zk="m-assistant-budget"')
    expect(html).toContain('上面是目前的进展')
    expect(html).toContain('data-action="m-budget-continue"')
    expect(html).not.toContain('data-action="m-blocked-resume"')
  })

  it('没有中断的命令（旧后端或普通阻塞）：仍是「继续 / 停止」', async () => {
    const qc = new QueryClient()
    qc.setQueryData(blockedDetailKey('t2'), { id: 't2', state: 'blocked' })
    const html = await renderHtml(wrap(qc, <BlockedCard taskId="t2" active message="超时" />))
    expect(html).toContain('data-action="m-blocked-resume"')
    expect(html).toContain('data-action="m-blocked-stop"')
    expect(html).not.toContain('data-action="m-effect-rerun"')
  })

  it('任务已不再阻塞：只显示说明，没有操作', async () => {
    const html = await renderHtml(wrap(new QueryClient(), <BlockedCard taskId="t3" active={false} message="超时" />))
    expect(html).not.toContain('data-action="m-blocked-resume"')
    expect(html).not.toContain('data-action="m-effect-rerun"')
  })
})
