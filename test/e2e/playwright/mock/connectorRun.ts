// 助理调用连接器（第 23.5.3 节，ADR-401～404）的对话剧本：
// 消息含 "演示待办" → connector_run 发现演示连接器还没连接 → 任务等员工授权（"需要连接"卡片）；
// 员工授权完成（connector.auth.poll 得到 done）后平台自动以"已连接，继续"回答，任务继续；选"这次不用"→ 助理说明做不了。
// 消息含 "企业连接器" → 公司还没开通：只有说明，没有按钮。
import { ApiFailure } from './backend.ts'

interface ScriptTask {
  id: string
  goal: string
  userId: string
  state: string
}
type Push<T> = (t: T, type: string, payload?: Record<string, unknown>) => void
type Finish<T> = (t: T, text: string) => void

const WAIT_ID = 'connect_demo'
const DONE = '已连接，继续'
const SKIP = '这次不用'

// 等授权的任务：授权完成时由连接器模拟（connectors.ts）调用 resumeConnectorWaiters 继续
const waiters = new Map<string, { userId: string; name: string; resume: () => void }>()

export function connectorRunScript<T extends ScriptTask>(t: T, push: Push<T>, finish: Finish<T>): boolean {
  if (t.goal.includes('企业连接器')) {
    push(t, 'tool_started', { turnSeq: 1, callId: 'k1', capabilityId: 'connector_run', title: '使用演示企业连接器' })
    push(t, 'tool_result', {
      callId: 'k1',
      capabilityId: 'connector_run',
      ok: false,
      error: true,
      code: 'connector_not_enabled',
      connector: { name: 'demo_org', title: '演示企业连接器', status: 'not_enabled', kind: 'read' },
    })
    finish(t, '公司还没有开通演示企业连接器，这件事我暂时做不了，需要管理员开通后再试。')
    return true
  }
  if (!t.goal.includes('演示待办')) return false
  push(t, 'tool_started', { turnSeq: 1, callId: 'k1', capabilityId: 'connector_run', title: '在演示连接器查看待办' })
  push(t, 'tool_result', {
    callId: 'k1',
    capabilityId: 'connector_run',
    ok: true,
    status: 'waiting_user',
    questionId: WAIT_ID,
    questions: [
      {
        id: WAIT_ID,
        kind: 'connector_connect',
        connector: 'demo',
        connectorTitle: '演示连接器',
        text: '助理要用你的演示连接器，需要你先授权一次。授权后助理会自动继续。',
        options: [DONE, SKIP],
      },
    ],
    connector: { name: 'demo', title: '演示连接器', status: 'not_connected', kind: 'read' },
  })
  push(t, 'state_change', { to: 'waiting_user', waitingFor: { type: 'user', id: WAIT_ID } })
  waiters.set(t.id, {
    userId: t.userId,
    name: 'demo',
    resume: () => {
      waiters.delete(t.id)
      if (t.state !== 'waiting_user') return
      push(t, 'state_change', { to: 'running' })
      push(t, 'tool_started', { turnSeq: 2, callId: 'k2', capabilityId: 'connector_run', title: '在演示连接器查看待办' })
      push(t, 'tool_result', {
        callId: 'k2',
        capabilityId: 'connector_run',
        ok: true,
        connector: { name: 'demo', title: '演示连接器', status: 'available', kind: 'read', action: '查看待办' },
      })
      finish(t, '你有 2 条待办：周五前交报销单；下周一的周会准备材料。')
    },
  })
  return true
}

/** 员工回答"需要连接"卡片：这次不用 → 助理说明；已连接 → 继续。不是本剧本的问题返回 false。 */
export function connectorRunAnswer<T extends ScriptTask>(
  t: T,
  answers: Record<string, unknown>,
  push: Push<T>,
  finish: Finish<T>,
): boolean {
  const v = answers[WAIT_ID]
  if (v === undefined) return false
  const w = waiters.get(t.id)
  if (v === DONE && w) {
    w.resume()
    return true
  }
  waiters.delete(t.id)
  push(t, 'state_change', { to: 'running' })
  finish(t, '好的，这次不用演示连接器。我看不到你的待办，你可以把待办截图发给我，我帮你整理。')
  return true
}

/** 授权完成：本人等这个连接器的任务自动继续（同后端 resumeConnectorWaiters）。 */
export function resumeConnectorWaiters(userId: string, name: string) {
  for (const w of [...waiters.values()]) if (w.userId === userId && w.name === name) w.resume()
}

/** 公司还没有开通（钉钉"CLI 访问管理"之类）：开始授权时的错误。 */
export const orgDisabledError = (title: string) =>
  new ApiFailure(403, 'forbidden', `公司${title}还没有开通助理访问，需要管理员开通`, {
    details: { reason: 'connector_org_disabled', connector: title },
  })
