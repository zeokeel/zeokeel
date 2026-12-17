// 对外发送闸门 connector_send（第 23.5.4.2 节，ADR-405～408）的对话剧本：
// 消息含 "评审改期" → 助理把 3 条飞书消息合成一次 connector_send → 对话里出批量确认卡（与真实后端 batchView 同结构）；
// 员工 "全部发送" 后逐项执行（每次查看推进一项，李四第一次失败），结束后任务继续、确认卡留下结果与 "重试失败的"。
// 消息含 "再提醒张三" → 命中会话内免确认：不出卡，直接发送，步骤显示完成。
import type { MockBackend } from './backend.ts'

interface ScriptTask {
  id: string
  goal: string
  state: string
}
type Push<T> = (t: T, type: string, payload?: Record<string, unknown>) => void
type Finish<T> = (t: T, text: string) => void
type Args = Record<string, unknown>

const MAIN = '各位好，周五 15:00 的评审会改到周六上午 10:00，地点不变，请相互转告。'

interface SendItem {
  target: string
  content: string
  status: 'pending' | 'done' | 'failed'
  error?: string
}

interface SendBatch {
  id: string
  status: string
  decidedVia?: string
  items: SendItem[]
  retries: number
  rule: boolean
  onDone?: () => void
}

const batches = new Map<string, SendBatch>()
const installed = new WeakSet<MockBackend>()

function view(b: SendBatch) {
  return {
    id: b.id,
    status: b.status,
    kind: 'batch',
    ...(b.decidedVia ? { decidedVia: b.decidedVia } : {}),
    capabilityId: 'platform.batch.connector_send',
    title: '通过飞书发送 3 条消息',
    app: '',
    clientId: 'agent',
    clientName: '助理',
    risk: 'medium',
    requiresReauth: false,
    reauthRequired: false,
    args: {},
    createdAt: new Date().toISOString(),
    expiresAt: new Date(Date.now() + 8 * 3600_000).toISOString(),
    batch: {
      action: '发送',
      total: b.items.length,
      mainContent: MAIN,
      differCount: 1,
      identity: '以公司飞书应用的名义发送',
      ruleAvailable: true,
      ruleLabel: '飞书 · 张三、李四、产品评审群',
      items: b.items.map((it, i) => ({
        index: i,
        target: it.target,
        content: it.content,
        differs: it.content !== MAIN,
        status: it.status,
        ...(it.error ? { error: it.error } : {}),
      })),
      succeeded: b.items.filter((it) => it.status === 'done').length,
      failed: b.items.filter((it) => it.status === 'failed').length,
    },
  }
}

/** 每次查看推进一项（模拟逐项执行）；全部结束后回灌任务一次。 */
function advance(b: SendBatch) {
  if (b.status !== 'approved') return
  const it = b.items.find((x) => x.status === 'pending')
  if (it) {
    if (it.target === '李四' && b.retries === 0)
      Object.assign(it, { status: 'failed', error: '对方已离职，消息发不出去' })
    else it.status = 'done'
  }
  if (b.items.every((x) => x.status !== 'pending')) {
    b.status = b.items.some((x) => x.status === 'done') ? 'executed' : 'failed'
    const done = b.onDone
    b.onDone = undefined
    done?.()
  }
}

/** 包住平台的确认能力：本剧本的批量确认在这里处理，其余交给原来的处理函数。 */
function install(backend: MockBackend) {
  if (installed.has(backend)) return
  installed.add(backend)
  const wrap = (cap: string, fn: (b: SendBatch, a: Args) => unknown) => {
    const prev = backend.caps.get(cap)
    backend.on(cap, (a: Args, ctx) => {
      const b = batches.get(String(a.id))
      if (b) return fn(b, a)
      if (!prev) throw new Error(`unknown capability ${cap}`)
      return prev.handler(a, ctx)
    })
  }
  wrap('platform.confirmation.view', (b) => {
    const v = view(b)
    advance(b)
    return v
  })
  wrap('platform.confirmation.decide', (b, a) => {
    if (b.status !== 'pending') return { id: b.id, status: b.status }
    if (a.decision === 'approve') {
      b.status = 'approved'
      b.decidedVia = 'ui'
      b.rule = a.rememberRule === true
    } else b.status = 'rejected'
    if (b.status === 'rejected') b.onDone?.()
    return { id: b.id, status: b.status }
  })
  wrap('platform.confirmation.retry_failed', (b) => {
    b.retries++
    for (const it of b.items) if (it.status === 'failed') Object.assign(it, { status: 'pending', error: undefined })
    b.status = 'approved'
    return { id: b.id, status: 'approved', retrying: 1 }
  })
}

export function connectorSendScript<T extends ScriptTask>(
  backend: MockBackend,
  t: T,
  push: Push<T>,
  finish: Finish<T>,
): boolean {
  const connector = { name: 'lark', title: '飞书', status: 'available', kind: 'outbound' }
  if (t.goal.includes('再提醒张三')) {
    push(t, 'tool_started', {
      turnSeq: 1,
      callId: 's1',
      capabilityId: 'connector_send',
      title: '通过飞书发送',
      sideEffect: true,
    })
    push(t, 'tool_result', { callId: 's1', capabilityId: 'connector_send', ok: true, sideEffect: true, connector })
    finish(t, '按你在这次对话里的设置，已经直接提醒了张三。')
    return true
  }
  if (!t.goal.includes('评审改期')) return false
  install(backend)
  const id = `cs-${t.id}`
  const b: SendBatch = {
    id,
    status: 'pending',
    retries: 0,
    rule: false,
    items: [
      { target: '张三', content: MAIN, status: 'pending' },
      { target: '李四', content: MAIN, status: 'pending' },
      { target: '产品评审群', content: `评审群的各位：${MAIN}`, status: 'pending' },
    ],
  }
  batches.set(id, b)
  push(t, 'tool_started', {
    turnSeq: 1,
    callId: 's1',
    capabilityId: 'connector_send',
    title: '通过飞书发送',
    sideEffect: true,
  })
  push(t, 'tool_result', {
    callId: 's1',
    capabilityId: 'connector_send',
    ok: true,
    sideEffect: true,
    pending: 'confirmation',
    confirmationId: id,
    connector,
  })
  push(t, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id } })
  b.onDone = () => {
    if (t.state !== 'waiting_approval') return
    push(t, 'state_change', { to: 'running' })
    if (b.status === 'rejected') {
      push(t, 'tool_result', { callId: 's1', capabilityId: 'connector_send', ok: false, error: true, resumed: true })
      finish(t, '好的，这一批没有发送。')
      return
    }
    push(t, 'tool_result', { callId: 's1', capabilityId: 'connector_send', ok: true, resumed: true })
    finish(t, '已发送 2 条；李四没发出去：对方已离职，消息发不出去。需要的话可以在卡片上点「重试失败的」。')
  }
  return true
}
