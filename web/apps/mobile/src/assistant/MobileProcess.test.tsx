import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentTaskEvent, assistantThread } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileProcessGroup } from './MobileProcess.tsx'

// 手机端处理过程一行（第 21.3.4.6 节，ADR-367、368；修 U1、U2、U3、B4、B5）

const { appendUserMessage, applyAgentEvent, groupProcess, initialConversationState } = assistantThread
type ProcessGroup = assistantThread.ProcessGroup

const never = { call: () => new Promise(() => {}) } as never
const wrap = (node: React.ReactNode) =>
  renderHtml(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>,
  )
const at = (s: number) => `2026-12-16T09:00:${String(s).padStart(2, '0')}Z`
const ev = (seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId: 't1',
  seq,
  at: at(seq),
  type,
  payload,
})
const groupOf = (events: AgentTaskEvent[]) =>
  groupProcess(
    events.reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '统计质数')).entries,
  ).find((i): i is ProcessGroup => i.kind === 'process') as ProcessGroup

const typical = [
  ev(1, 'state_change', { to: 'running' }),
  ev(2, 'assistant_thinking_delta', { seq: 1, text: 'Need to count primes.' }),
  ev(4, 'assistant_message', { seq: 1, text: '' }),
  ev(5, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'cd "$WORK" && python3 count_primes.py' }),
  ev(7, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: true }),
  ev(8, 'assistant_thinking_delta', { seq: 2, text: 'Now finish.' }),
  ev(9, 'assistant_delta', { seq: 2, delta: '共 25 个。' }),
  ev(10, 'state_change', { to: 'done' }),
]

describe('手机端处理过程（U1）', () => {
  it('完成：一行 "处理过程 · N 步 · 处理 X 秒"，默认收起', async () => {
    const h = await wrap(<MobileProcessGroup group={groupOf(typical)} taskState="done" />)
    expect(h).toContain('data-zk="m-chat-process"')
    // N6（ADR-374）：处理用时；操作栏是 "共 Y 秒"
    expect(h).toContain('处理过程 · 1 步 · 处理 7 秒')
    expect(h).not.toContain('Need to count primes')
    expect(h).not.toContain('运行 Python 脚本')
  })
  it('展开：思考计时与业务化的命令标题按时间顺序', async () => {
    const h = await wrap(<MobileProcessGroup group={groupOf(typical)} taskState="done" defaultOpen />)
    const a = h.indexOf('已思考 2 秒')
    const b = h.indexOf('运行 Python 脚本 count_primes.py')
    const c = h.indexOf('已思考 1 秒')
    expect(a).toBeGreaterThanOrEqual(0)
    expect(b).toBeGreaterThan(a)
    expect(c).toBeGreaterThan(b)
    expect(h).not.toContain('Need to count primes')
  })
  it('运行中：显示当前动作', async () => {
    const h = await wrap(
      <MobileProcessGroup
        group={groupOf([
          ev(1, 'state_change', { to: 'running' }),
          ev(2, 'tool_started', {
            callId: 'c1',
            capabilityId: 'bash',
            command: 'python3 a.py',
            description: '统计质数',
          }),
        ])}
        taskState="running"
      />,
    )
    expect(h).toContain('正在统计质数…')
  })
  it('B4：停止后全部成功的不显示已中断', async () => {
    const h = await wrap(
      <MobileProcessGroup
        group={groupOf([
          ev(1, 'state_change', { to: 'running' }),
          ev(2, 'tool_started', { callId: 'c1', capabilityId: 'memory_search', title: '查找记忆' }),
          ev(3, 'tool_result', { callId: 'c1', capabilityId: 'memory_search', ok: true }),
          ev(4, 'state_change', { to: 'cancelled' }),
        ])}
        taskState="cancelled"
      />,
    )
    expect(h).toContain('data-status="done"')
    expect(h).not.toContain('已中断')
  })
})

describe('N3：任务成功时中间失败的步骤只是灰色附注（ADR-373）', () => {
  const retried = (end: string) => [
    ev(1, 'state_change', { to: 'running' }),
    ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'python -c 1' }),
    ev(3, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: false }),
    ev(4, 'tool_started', { callId: 'c2', capabilityId: 'bash', command: 'python3 -c 1' }),
    ev(6, 'tool_result', { callId: 'c2', capabilityId: 'bash', ok: true }),
    ev(7, 'assistant_delta', { seq: 1, delta: '好了' }),
    ev(8, 'state_change', { to: end }),
  ]
  it('任务完成：✓ + 处理用时 + 灰色 "其中 1 步出错"', async () => {
    const h = await wrap(<MobileProcessGroup group={groupOf(retried('done'))} taskState="done" />)
    expect(h).toContain('data-status="done"')
    expect(h).toContain('处理过程 · 2 步 · 处理 4 秒')
    expect(h).toContain('data-zk="m-process-retried"')
    expect(h).toContain('其中 1 步出错')
    expect(h).not.toContain('未成功')
    expect(h).toContain('✓')
  })
  // fix8 X6：附注与标题同一段文字（间距一致），措辞中性 "其中 N 步出错"
  it('附注与标题同一段文字、间距一致，措辞中性', async () => {
    const h = await wrap(<MobileProcessGroup group={groupOf(retried('done'))} taskState="done" />)
    expect(h).toMatch(
      /class="m-process-label">处理过程 · 2 步 · 处理 4 秒<span class="m-process-meta" data-zk="m-process-retried"> · 其中 1 步出错<\/span><\/span>/,
    )
    expect(h).not.toContain('重试')
  })
  it('任务失败：才显示失败', async () => {
    const h = await wrap(<MobileProcessGroup group={groupOf(retried('failed'))} taskState="failed" />)
    expect(h).toContain('data-status="failed"')
    expect(h).toContain('其中 1 步未成功')
    expect(h).not.toContain('m-process-retried')
  })
})

describe('等员工授权连接器的步骤（r7 遗留 2）', () => {
  const events = [
    ev(1, 'state_change', { to: 'running' }),
    ev(2, 'tool_started', { callId: 'c1', capabilityId: 'connector_run' }),
    ev(3, 'tool_result', {
      callId: 'c1',
      capabilityId: 'connector_run',
      ok: false,
      connector: { name: 'dingtalk', title: '钉钉', status: 'expired', wechat: true },
    }),
    ev(4, 'assistant_delta', { seq: 1, delta: '请先重新授权钉钉' }),
    ev(5, 'state_change', { to: 'done' }),
  ]
  it('不计入 "其中 N 步出错"', async () => {
    const h = await wrap(<MobileProcessGroup group={groupOf(events)} taskState="done" />)
    expect(h).not.toContain('步出错')
    expect(h).not.toContain('data-zk="m-process-retried"')
    const open = await wrap(<MobileProcessGroup group={groupOf(events)} taskState="done" defaultOpen />)
    expect(open).toContain('data-step-state="auth"')
    expect(open).toContain('需要授权')
  })
})
