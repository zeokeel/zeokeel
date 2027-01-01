import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentTaskEvent, assistantThread } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import { describe, expect, it } from 'vitest'
import { APPS_QUERY_KEY } from '../../shared/apps.ts'
import { renderHtml } from '../../shared/testing.tsx'
import { ProcessGroupView } from './ProcessGroup.tsx'
import { ThreadEntries } from './ThreadView.tsx'

// 处理过程一行（第 21.3.4.6 节，ADR-367、368；修 U1、U2、U3、B4、B5）

const { appendUserMessage, applyAgentEvent, groupProcess, initialConversationState } = assistantThread
type ConversationState = assistantThread.ConversationState
type ProcessGroup = assistantThread.ProcessGroup

const never = { call: () => new Promise(() => {}) } as never
function wrap(node: React.ReactNode) {
  const qc = new QueryClient()
  qc.setQueryData(APPS_QUERY_KEY, [])
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <App>{node}</App>
      </RendererProvider>
    </QueryClientProvider>
  )
}
const html = (node: React.ReactNode) => renderHtml(wrap(node))

const at = (s: number) => `2026-12-16T09:00:${String(s).padStart(2, '0')}Z`
const ev = (seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId: 't1',
  seq,
  at: at(seq),
  type,
  payload,
})
const run = (events: AgentTaskEvent[]): ConversationState =>
  events.reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '统计质数'))

const typical = (end = true) =>
  run([
    ev(1, 'state_change', { to: 'running' }),
    ev(2, 'assistant_thinking_delta', { seq: 1, text: 'Need to count primes with write_file.' }),
    ev(4, 'assistant_message', { seq: 1, text: '' }),
    ev(5, 'tool_started', {
      callId: 'c1',
      capabilityId: 'bash',
      command: `cd "$WORK" && cat > count_primes.py <<'EOF'\nprint(25)\nEOF\npython3 count_primes.py`,
    }),
    ev(7, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: true }),
    ev(8, 'assistant_thinking_delta', { seq: 2, text: 'Write the report.' }),
    ev(9, 'assistant_message', { seq: 2, text: '' }),
    ev(10, 'tool_started', {
      callId: 'c2',
      capabilityId: 'bash',
      command: 'ls outputs',
      description: '检查交付区里的文件',
    }),
    ev(11, 'tool_result', { callId: 'c2', capabilityId: 'bash', ok: true }),
    ev(12, 'assistant_thinking_delta', { seq: 3, text: 'Now finish.' }),
    ev(13, 'assistant_delta', { seq: 3, delta: '**共 25 个质数。**' }),
    ev(14, 'assistant_message', { seq: 3, text: '**共 25 个质数。**' }),
    ...(end ? [ev(20, 'state_change', { to: 'done' })] : []),
  ])

const groupOf = (s: ConversationState) =>
  groupProcess(s.entries).find((i): i is ProcessGroup => i.kind === 'process') as ProcessGroup

describe('处理过程一行（U1）', () => {
  it('完成后只有一行 "处理过程 · N 步 · 处理 X 秒"，思考原文与步骤默认收起', async () => {
    const s = typical()
    const h = await html(<ProcessGroupView group={groupOf(s)} taskState="done" />)
    expect(h).toContain('data-zk="chat-process"')
    expect(h).toContain('data-status="done"')
    // N6（ADR-374）：这一行是处理用时，操作栏是 "共 Y 秒"
    expect(h).toContain('处理过程 · 2 步 · 处理 11 秒')
    expect(h).not.toContain('用时')
    expect(h).toContain('aria-expanded="false"')
    expect(h).not.toContain('Need to count primes')
    expect(h).not.toContain('已思考')
    expect(h).not.toContain('运行 Python 脚本')
  })

  it('展开后按时间顺序列出思考与步骤；每段思考都有用时（最后一段也有）；思考原文再点一下才显示', async () => {
    const s = typical()
    const h = await html(<ProcessGroupView group={groupOf(s)} taskState="done" defaultOpen />)
    const order = [
      '已思考 2 秒',
      '运行 Python 脚本 count_primes.py',
      '已思考 1 秒',
      '检查交付区里的文件',
      '已思考 1 秒',
    ]
    let from = 0
    for (const text of order) {
      const i = h.indexOf(text, from)
      expect(i, text).toBeGreaterThanOrEqual(0)
      from = i + text.length
    }
    expect(h).not.toContain('已思考<')
    expect(h).not.toContain('Need to count primes')
    expect(h).not.toContain('cd &quot;$WORK&quot;')
  })

  it('运行中：这一行显示当前动作与已用时', async () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'python3 count_primes.py' }),
    ])
    const h = await html(<ProcessGroupView group={groupOf(s)} taskState="running" />)
    expect(h).toContain('正在运行 Python 脚本 count_primes.py…')
    expect(h).toContain('data-status="running"')
  })

  it('运行中正在思考：正在思考…', async () => {
    const s = run([ev(1, 'state_change', { to: 'running' }), ev(2, 'assistant_thinking_delta', { seq: 1, text: 'hm' })])
    const h = await html(<ProcessGroupView group={groupOf(s)} taskState="running" />)
    expect(h).toContain('正在思考…')
    expect(h).not.toContain('hm<')
  })

  it('展开纯思考运行中：思考用时只显示一次，外层摘要不重复计时', async () => {
    const s = run([ev(1, 'state_change', { to: 'running' }), ev(2, 'assistant_thinking_delta', { seq: 1, text: 'hm' })])
    const h = await html(<ProcessGroupView group={groupOf(s)} taskState="running" defaultOpen />)
    expect(h).toContain('正在思考…')
    expect(h.match(/已用/g) ?? []).toHaveLength(1)
    expect(h).toContain('思考中…')
  })

  it('只有思考的简单问答：已思考 N 秒；不到 1 秒也写清楚', async () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'assistant_thinking_delta', { seq: 1, text: 'easy' }),
      ev(5, 'assistant_delta', { seq: 1, delta: '你好' }),
      ev(6, 'state_change', { to: 'done' }),
    ])
    expect(await html(<ProcessGroupView group={groupOf(s)} taskState="done" />)).toContain('已思考 3 秒')
    const quick = run([
      ev(2, 'assistant_thinking_delta', { seq: 1, text: 'easy' }),
      ev(2, 'assistant_delta', { seq: 1, delta: '你好' }),
      ev(3, 'state_change', { to: 'done' }),
    ])
    expect(await html(<ProcessGroupView group={groupOf(quick)} taskState="done" />)).toContain('已思考（不到 1 秒）')
  })

  it('B4：停止后全部成功的处理过程不显示已中断 / 已停止', async () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'memory_search', title: '查找记忆' }),
      ev(3, 'tool_result', { callId: 'c1', capabilityId: 'memory_search', ok: true }),
      ev(4, 'state_change', { to: 'cancelled' }),
    ])
    const h = await html(<ProcessGroupView group={groupOf(s)} taskState="cancelled" />)
    expect(h).toContain('data-status="done"')
    expect(h).not.toContain('已中断')
    expect(h).not.toContain('已停止')
  })
})

describe('对话里的处理过程（ThreadEntries）', () => {
  it('一轮回答：一行处理过程 + Markdown 回答，没有单独的 "已思考" 行', async () => {
    const s = typical()
    const h = await html(<ThreadEntries chat={s} onAnswered={() => {}} />)
    expect(h.match(/data-zk="chat-process"/g)).toHaveLength(1)
    expect(h).not.toContain('data-zk="chat-thinking"')
    expect(h).not.toContain('data-zk="chat-steps"')
    expect(h).toContain('<strong>共 25 个质数。</strong>')
    expect(h.indexOf('chat-process')).toBeLessThan(h.indexOf('共 25 个质数'))
  })
})

describe('N3：任务成功时中间失败的步骤只是灰色附注（ADR-373）', () => {
  const retried = (end: string) =>
    run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'python -c "import docx"' }),
      ev(3, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: false }),
      ev(4, 'tool_started', { callId: 'c2', capabilityId: 'bash', command: 'python3 -c "import docx"' }),
      ev(9, 'tool_result', { callId: 'c2', capabilityId: 'bash', ok: true }),
      ev(10, 'assistant_delta', { seq: 1, delta: '好了' }),
      ev(11, 'assistant_message', { seq: 1, text: '好了' }),
      ev(12, 'state_change', { to: end }),
    ])

  it('任务完成：✓ + 用时，失败数写成灰色 "其中 1 步出错"，不用红色', async () => {
    const h = await html(<ProcessGroupView group={groupOf(retried('done'))} taskState="done" />)
    expect(h).toContain('data-status="done"')
    expect(h).toContain('处理过程 · 2 步 · 处理 7 秒')
    expect(h).toContain('data-zk="chat-process-retried"')
    expect(h).toContain('其中 1 步出错')
    expect(h).not.toContain('未成功')
    expect(h).not.toContain('exclamation-circle')
    expect(h).toContain('anticon-check')
  })

  // fix8 X6：附注与标题同一行文字，" · " 间距与 "处理过程 · 2 步 · 处理 7 秒" 一致（不再由弹性布局的间隙多出一截）；
  // 无法判断是否真的重试过，措辞统一为中性的 "其中 N 步出错"，仍是灰色。
  it('附注与标题同一段文字、间距一致，措辞中性', async () => {
    const h = await html(<ProcessGroupView group={groupOf(retried('done'))} taskState="done" />)
    expect(h).toMatch(
      /data-zk="chat-process-label"[^>]*>处理过程 · 2 步 · 处理 7 秒<span class="zk-process-meta" data-zk="chat-process-retried"> · 其中 1 步出错<\/span><\/span>/,
    )
    expect(h).not.toContain('重试')
  })

  it('任务失败：才用红色失败', async () => {
    const h = await html(<ProcessGroupView group={groupOf(retried('failed'))} taskState="failed" />)
    expect(h).toContain('data-status="failed"')
    expect(h).toContain('其中 1 步未成功')
    expect(h).not.toContain('chat-process-retried')
  })
})

describe('等员工授权连接器的步骤（r7 遗留 2）', () => {
  const connectRun = () =>
    run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'connector_run' }),
      ev(3, 'tool_result', {
        callId: 'c1',
        capabilityId: 'connector_run',
        ok: false,
        connector: { name: 'dingtalk', title: '钉钉', status: 'not_connected', wechat: true },
      }),
      ev(4, 'assistant_message', { seq: 2, text: '请先到平台授权钉钉' }),
      ev(5, 'state_change', { to: 'done' }),
    ])
  it('不显示 "其中 N 步出错"；展开后这一步是中性的 "需要授权"，不是 "未成功"', async () => {
    const s = connectRun()
    const g = groupProcess(s.entries).find((i) => i.kind === 'process') as ProcessGroup
    const h = await html(<ProcessGroupView group={g} taskState="done" defaultOpen />)
    expect(h).not.toContain('步出错')
    expect(h).toContain('data-step-state="auth"')
    expect(h).toContain('需要授权')
    expect(h).not.toContain('未成功')
  })
})
