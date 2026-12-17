// 回答操作栏、编辑重发、自动标题与富渲染（第 21.3.4.5 节，ADR-331～334）的模拟：
// - platform.assistant.feedback.set / list / stats：内存中按任务记一条评价；
// - personal.chat 的 replaceFrom：从该轮起替换（之前的消息与任务不再出现在对话里）；
// - 会话 titleSource：新会话为 message，首轮完成后下次读列表时生成标题（auto），改名后为 user；
// - 消息含 "流程图与公式"：回答带代码块（js）、Mermaid 图、KaTeX 公式与表格。
import { ApiFailure, type Args, type CallCtx, type MockBackend, notFound } from './backend.ts'

type Task = { id: string; conversationId: string; userId: string; goal: string; state: string }
type Conv = {
  id: string
  userId: string
  title: string
  titleSource?: string
  messages: Array<{ taskId?: string }>
}
type Finish<T> = (t: T, text: string) => void

export const RICH_ANSWER = [
  '## 审批流程说明',
  '',
  '报销按下面的流程审批：',
  '',
  '```mermaid',
  'flowchart LR',
  '  A[员工提交] --> B{金额 > 5000?}',
  '  B -- 是 --> C[部门经理]',
  '  B -- 否 --> D[财务审核]',
  '  C --> D',
  '```',
  '',
  '应付金额按 $x = a \\times (1 - r)$ 计算，其中 $r$ 为折扣率：',
  '',
  '$$',
  '\\sum_{i=1}^{n} a_i \\cdot (1 - r_i)',
  '$$',
  '',
  '| 级别 | 金额上限 | 审批人 |',
  '|---|---|---|',
  '| 一级 | 5000 | 财务 |',
  '| 二级 | 50000 | 部门经理 |',
  '',
  '```js',
  '// 计算应付金额',
  'const pay = (amount, rate) => amount * (1 - rate)',
  '```',
].join('\n')

export function richScript<T extends Task>(t: T, finish: Finish<T>): boolean {
  if (!t.goal.includes('流程图与公式')) return false
  finish(t, RICH_ANSWER)
  return true
}

const TERMINAL = new Set(['done', 'failed', 'cancelled'])

/** personal.chat 的 replaceFrom（ADR-332）：校验后删掉该轮及之后的消息与任务。 */
export function applyReplaceFrom<T extends Task>(conv: Conv, tasks: Map<string, T>, replaceFrom: unknown): void {
  if (replaceFrom === undefined || replaceFrom === null || replaceFrom === '') return
  const target = tasks.get(String(replaceFrom))
  if (!target || target.conversationId !== conv.id)
    throw new ApiFailure(400, 'validation', '要重新开始的那一轮不在这个对话里，请刷新后再试')
  const mineTasks = [...tasks.values()].filter((x) => x.conversationId === conv.id)
  if (mineTasks.some((x) => !TERMINAL.has(x.state))) throw new ApiFailure(409, 'conflict', '还有进行中的任务，请先停止')
  const idx = conv.messages.findIndex((m) => m.taskId === target.id)
  const removed = new Set(conv.messages.slice(idx).map((m) => m.taskId))
  conv.messages.splice(idx)
  for (const id of removed) if (id) tasks.delete(id)
}

// 被停止的对话（N5）：后台生成标题要几秒，模拟为第一次在列表里看到停止后约 1.5 秒才写入（fix8 X3：前端要短轮询才看得到）
const stoppedSeenAt = new WeakMap<Conv, number>()
const STOPPED_TITLE_DELAY_MS = 1500

/** 列表读取时：首轮完成（或被停止且已过一会儿）且仍为 message 的会话生成简短标题（ADR-333）。 */
export function autoTitleOnList(conv: Conv, last: { state: string; goal: string } | undefined): void {
  if (conv.titleSource !== 'message' || !last) return
  if (last.state === 'cancelled') {
    const seen = stoppedSeenAt.get(conv)
    if (seen === undefined) {
      stoppedSeenAt.set(conv, Date.now())
      return
    }
    if (Date.now() - seen < STOPPED_TITLE_DELAY_MS) return
  } else if (last.state !== 'done') return
  conv.title =
    last.goal
      .replace(/^(请|帮我|麻烦)/, '')
      .replace(/[，。！？,.!?].*$/, '')
      .slice(0, 12) || conv.title
  conv.titleSource = 'auto'
}

export interface FeedbackRow {
  taskId: string
  userId: string
  conversationId: string
  rating: 'up' | 'down'
  reason?: string
  comment?: string
  updatedAt: string
}

/** 回答评价能力（ADR-331）。tasks 为空时只注册 stats（管理员页面单独使用）。 */
export function installFeedback<T extends Task>(
  b: MockBackend,
  tasks: Map<string, T> | undefined,
  seed: FeedbackRow[] = [],
): FeedbackRow[] {
  const rows: FeedbackRow[] = [...seed]
  if (tasks) {
    b.on('platform.assistant.feedback.set', (a: Args, ctx: CallCtx) => {
      const t = tasks.get(String(a.taskId))
      if (!t || t.userId !== ctx.user.id) throw notFound('这条回答不存在')
      const i = rows.findIndex((r) => r.taskId === t.id)
      if (i >= 0) rows.splice(i, 1)
      if (a.rating === 'none') return { taskId: t.id, rating: 'none' }
      const row: FeedbackRow = {
        taskId: t.id,
        userId: ctx.user.id,
        conversationId: t.conversationId,
        rating: a.rating === 'down' ? 'down' : 'up',
        ...(a.reason ? { reason: String(a.reason) } : {}),
        ...(a.comment ? { comment: String(a.comment) } : {}),
        updatedAt: new Date().toISOString(),
      }
      rows.push(row)
      return { taskId: t.id, rating: row.rating }
    })
    b.on('platform.assistant.feedback.list', (a: Args, ctx: CallCtx) => ({
      items: rows
        .filter((r) => r.conversationId === String(a.conversationId) && r.userId === ctx.user.id)
        .map(({ taskId, rating, reason, comment, updatedAt }) => ({ taskId, rating, reason, comment, updatedAt })),
    }))
  }
  b.on('platform.assistant.feedback.stats', (a: Args) => {
    const reasons = new Map<string, number>()
    for (const r of rows.filter((x) => x.rating === 'down'))
      reasons.set(r.reason ?? 'none', (reasons.get(r.reason ?? 'none') ?? 0) + 1)
    return {
      days: Number(a.days ?? 30),
      up: rows.filter((r) => r.rating === 'up').length,
      down: rows.filter((r) => r.rating === 'down').length,
      reasons: [...reasons].map(([reason, count]) => ({ reason, count })).sort((x, y) => y.count - x.count),
      recent: rows
        .filter((r) => r.rating === 'down' && (r.reason || r.comment))
        .slice(-20)
        .reverse()
        .map((r) => ({
          taskId: r.taskId,
          ...(r.reason ? { reason: r.reason } : {}),
          ...(r.comment ? { comment: r.comment } : {}),
          updatedAt: r.updatedAt,
          userName: b.userById(r.userId)?.displayName ?? '',
          question: tasks?.get(r.taskId)?.goal ?? '',
        })),
    }
  })
  return rows
}
