// 任务中心与任务通知的纯逻辑（第 21.3.10 节，ADR-353）：顶栏 "任务" 弹层的分组、数量、跳转，
// 以及任务状态变化 → 站内提示 / 浏览器通知的判定。数据来自 platform.agent.task.list（本人任务，新的在前）。

import { type AgentTaskItem, conversationTaskPath } from '@zeokeel/api-client'

const TERMINAL = new Set(['done', 'failed', 'cancelled'])
const isTerminalTaskState = (s: string) => TERMINAL.has(s)

/** 浏览器通知开关（每个浏览器各自授权，所以存本地，不存个人偏好）。 */
export const DESKTOP_NOTIFY_KEY = 'zeokeel.desktopNotify'

/** "最近结束" 只看 24 小时内、最多 5 条。 */
const RECENT_MS = 24 * 3600_000
const RECENT_MAX = 5

const RUNNING = new Set(['queued', 'running', 'waiting_external'])
const WAITING = new Set(['waiting_user', 'waiting_approval', 'blocked'])

export interface TaskGroups {
  /** 排队、运行中（助理在干活）。 */
  running: AgentTaskItem[]
  /** 等你回答、等你确认、已暂停（需要本人处理）。 */
  waiting: AgentTaskItem[]
  /** 24 小时内结束的（完成、失败、取消）。 */
  recent: AgentTaskItem[]
}

export function groupTasks(items: readonly AgentTaskItem[], now: number): TaskGroups {
  const out: TaskGroups = { running: [], waiting: [], recent: [] }
  for (const t of items) {
    if (RUNNING.has(t.state)) out.running.push(t)
    else if (WAITING.has(t.state)) out.waiting.push(t)
    else if (out.recent.length < RECENT_MAX && now - Date.parse(t.updatedAt) <= RECENT_MS) out.recent.push(t)
  }
  return out
}

/** 顶栏 "任务" 的数量：未结束的任务（进行中 + 等你处理）。 */
export function activeTaskCount(items: readonly AgentTaskItem[] | undefined): number {
  return (items ?? []).filter((t) => !isTerminalTaskState(t.state)).length
}

/** 点任务：回到对话并定位到任务卡片（ADR-247）；没有会话时到任务详情。 */
export function taskPath(t: Pick<AgentTaskItem, 'id' | 'conversationId'>): string {
  return t.conversationId
    ? conversationTaskPath(t.conversationId, t.id)
    : `/assistant/tasks/${encodeURIComponent(t.id)}`
}

const STATE_LABELS = new Set([
  'queued',
  'running',
  'waiting_external',
  'waiting_user',
  'waiting_approval',
  'blocked',
  'done',
  'failed',
  'cancelled',
])
const WAIT_KINDS = new Set(['question', 'command', 'browser', 'form', 'confirm', 'approval', 'external'])

/** 任务状态文案键：等待中的按等待类型细分（等你回答 / 等你允许命令 / 等你确认操作…，U12）；未知状态为 "处理中"。 */
export function taskStateLabelKey(t: Pick<AgentTaskItem, 'state' | 'waitKind'>): string {
  if (t.state.startsWith('waiting_') && t.waitKind && WAIT_KINDS.has(t.waitKind))
    return `chrome.tasks.wait.${t.waitKind}`
  return `chrome.tasks.state.${STATE_LABELS.has(t.state) ? t.state : 'other'}`
}

export type TaskNoticeKind = 'done' | 'failed' | 'waiting' | 'blocked'

export interface TaskNotice {
  task: AgentTaskItem
  kind: TaskNoticeKind
}

function noticeKind(state: string): TaskNoticeKind | undefined {
  switch (state) {
    case 'done':
      return 'done'
    case 'failed':
      return 'failed'
    case 'waiting_user':
    case 'waiting_approval':
      return 'waiting'
    case 'blocked':
      return 'blocked'
    default:
      return undefined // 取消是本人操作；运行中不通知
  }
}

/**
 * 两次轮询之间值得通知的状态变化：上次未结束、这次变为完成 / 失败 / 等你 / 暂停；
 * 第一次看到的任务只在本页打开（mountedAt）之后创建、且已处于等你或失败时通知（打开页面时不补发旧任务）。
 */
export function taskTransitions(
  prev: ReadonlyMap<string, string>,
  items: readonly AgentTaskItem[],
  mountedAt: number,
): TaskNotice[] {
  const out: TaskNotice[] = []
  for (const t of items) {
    const kind = noticeKind(t.state)
    if (!kind) continue
    const before = prev.get(t.id)
    if (before === undefined) {
      if ((kind === 'waiting' || kind === 'failed') && Date.parse(t.createdAt) >= mountedAt) out.push({ task: t, kind })
      continue
    }
    if (before !== t.state && !isTerminalTaskState(before)) out.push({ task: t, kind })
  }
  return out
}

export type DesktopNotifyMode = 'unsupported' | 'denied' | 'off' | 'on'

export function desktopNotifyMode(s: {
  supported: boolean
  permission: NotificationPermission
  enabled: boolean
}): DesktopNotifyMode {
  if (!s.supported) return 'unsupported'
  if (s.permission === 'denied') return 'denied'
  return s.enabled && s.permission === 'granted' ? 'on' : 'off'
}

/**
 * 通知怎么送达：页面在后台 → 浏览器通知（已开启时）；在前台但没在看这段对话 → 站内提示；
 * 正在看这段对话 → 不打扰（对话里本来就看得到）。站内通知中心（铃铛）由后端照常写入，与此无关。
 */
/** 状态变化后等这么久再决定提醒方式（让发送后的路由跳转先完成）。 */
export const NOTICE_SETTLE_MS = 1500

export function notifyDelivery(
  env: { visible: boolean; pathname: string; desktop: DesktopNotifyMode },
  t: Pick<AgentTaskItem, 'conversationId'>,
): 'desktop' | 'toast' | 'none' {
  if (!env.visible) return env.desktop === 'on' ? 'desktop' : 'none'
  const here = t.conversationId && env.pathname === `/assistant/c/${encodeURIComponent(t.conversationId)}`
  return here ? 'none' : 'toast'
}

/** 站内任务通知与底部输入区之间的留白（工作台输入框约 100px 高；通知固定在右下角时上移避开）。 */
export const TASK_NOTICE_BOTTOM_GAP = 120

/** 通知卡片样式：保留层叠通知自身的 --notification-y 偏移，再统一上移。 */
export function taskNoticeStyle(): { bottom: string } {
  return { bottom: `calc(var(--notification-y) + ${TASK_NOTICE_BOTTOM_GAP}px)` }
}
