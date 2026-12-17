// 流式呈现（第 21.3.4.2 节，ADR-323～326）的模拟：
// - 消息含 "长报告"：先思考约 1.2 秒（assistant_thinking_delta），再每 250ms 吐一段正文，共约 10 秒后结束；
//   期间可点 "停止"（platform.agent.task.cancel）→ 任务 cancelled，之后不再吐字；
// - 消息含 "想一想"：思考约 2 秒后给出简短结论并结束（"已思考 N 秒" 折叠块）。
// 增量按时间推入事件列表，SSE 路由在有新事件时返回（客户端按 since 续接），与真实后端的逐批推送等价。
import { ApiFailure, type Args, type CallCtx, type MockBackend, notFound } from './backend.ts'

type Task = { id: string; goal: string; state: string; userId: string }
type Push<T> = (t: T, type: string, payload?: Record<string, unknown>) => void
type Finish<T> = (t: T, text: string) => void

// 与 assistant.ts 的 finish（assistant_message seq=2）同一回合，整段消息替换增量
const TURN = 2

const timers = new Map<string, ReturnType<typeof setInterval>>()

const REPORT = [
  '## 本周销售周报\n\n',
  '本周共新增商机 **12** 条，',
  '合计预计金额 186 万元，',
  '较上周增长 18%。\n\n',
  '### 重点进展\n\n',
  '- 华东精密扩容项目进入方案报价阶段；\n',
  '- 远航物流续约已完成合同审批；\n',
  '- 新签 3 家制造业客户。\n\n',
  '### 风险与建议\n\n',
  '| 事项 | 风险 | 建议 |\n|---|---|---|\n',
  '| 华南大区回款 | 中 | 本周内与财务对账 |\n',
  '| 新客户交付 | 低 | 提前排好实施人员 |\n\n',
  '整体来看，',
  '本周进展顺利，',
  '下周重点跟进两个大单的报价。',
]

export function streamScript<T extends Task>(t: T, push: Push<T>, finish: Finish<T>): boolean {
  const g = t.goal
  if (!g.includes('长报告') && !g.includes('想一想')) return false
  push(t, 'state_change', { to: 'running' })
  const thinking = g.includes('长报告')
    ? ['先确认周报的范围：本周新增商机、', '重点进展和风险。', '数据按负责人汇总后再给建议。']
    : ['这个问题要先比较两种方案的成本，', '再看实施周期，', '最后给出建议。']
  let tick = 0
  const chunks = g.includes('长报告') ? REPORT : ['建议选方案 B：', '成本低 20%，', '两周内可以上线。']
  const thinkTicks = g.includes('长报告') ? 5 : 8
  const timer = setInterval(() => {
    if (t.state !== 'running') {
      clearInterval(timer)
      timers.delete(t.id)
      return
    }
    if (tick < thinking.length) {
      push(t, 'assistant_thinking_delta', { seq: TURN, index: tick, text: thinking[tick] })
    } else if (tick >= thinkTicks && tick - thinkTicks < chunks.length) {
      const i = tick - thinkTicks
      push(t, 'assistant_delta', { seq: TURN, index: i, text: chunks[i] })
    } else if (tick - thinkTicks >= chunks.length) {
      clearInterval(timer)
      timers.delete(t.id)
      finish(t, chunks.join(''))
      return
    }
    tick++
  }, 250)
  timers.set(t.id, timer)
  return true
}

/** platform.agent.task.cancel：非终态 → cancelled（停止生成，ADR-324）；终态返回 conflict。 */
export function installStreamCancel<T extends Task>(
  b: MockBackend,
  tasks: Map<string, T>,
  push: Push<T>,
  terminal: Set<string>,
): void {
  b.on('platform.agent.task.cancel', (a: Args, ctx: CallCtx) => {
    const t = tasks.get(String(a.taskId))
    if (!t || t.userId !== ctx.user.id) throw notFound('任务不存在')
    if (terminal.has(t.state)) throw new ApiFailure(409, 'conflict', '任务已结束')
    const from = t.state
    push(t, 'state_change', { from, to: 'cancelled', actor: ctx.user.id, trigger: 'user_cancel' })
    const timer = timers.get(t.id)
    if (timer) clearInterval(timer)
    timers.delete(t.id)
    return { taskId: t.id, state: 'cancelled' }
  })
}
