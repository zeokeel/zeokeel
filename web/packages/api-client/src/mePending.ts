// 待我处理与通知去处（ADR-244～247）：platform.me.pending、platform.confirmation.list 的类型与调用，
// 平台页面链接 → 路由路径、旧通知（没有链接）按类别推断去处。控制台与移动端共用（两端路由同构，移动端由 basename 加 /m）。
// 后端 internal/platform/me_pending.go、internal/workflow/channels_im.go（pageLinkPath，共用 notification_links.json）。

import type { ApiClient, CallOptions } from './client.ts'
import { asString } from './json.ts'
import type { NotificationItem, NotificationLink } from './platform.ts'
import type { TodoItem } from './todo.ts'

export interface PendingConfirmationItem {
  id: string
  /** 业务化标题："在客户关系管理里删除客户"。 */
  title: string
  app?: string
  appName?: string
  /** 发起方名称（客户端名、"助理"）。 */
  clientName: string
  source: 'agent' | 'client'
  risk: string
  preview?: string
  createdAt: string
  expiresAt: string
  taskId?: string
  conversationId?: string
}

export type PendingAssistantKind = 'question' | 'command' | 'confirm' | 'blocked'

export interface PendingAssistantItem {
  conversationId: string
  taskId: string
  conversationTitle: string
  kind: PendingAssistantKind
  /** 业务化标题："助理在问你：……" "助理需要你确认：……"。 */
  title: string
  goal?: string
  since: string
  expiresAt?: string
}

export interface MePendingOutput {
  total: number
  assistant: { count: number; items: PendingAssistantItem[] }
  confirmations: { count: number; items: PendingConfirmationItem[] }
  todos: { count: number; approvals: number; items: TodoItem[] }
  browser: { count: number }
}

export interface ConfirmationListOutput {
  items: PendingConfirmationItem[]
  count: number
}

/** 待我处理汇总（仅界面）。 */
export function fetchMePending(client: ApiClient, opts?: CallOptions): Promise<MePendingOutput> {
  return client.call<MePendingOutput>('platform.me.pending', {}, opts)
}

/** 本人待确认（仅界面）。 */
export function listMyConfirmations(
  client: ApiClient,
  limit = 20,
  opts?: CallOptions,
): Promise<ConfirmationListOutput> {
  return client.call<ConfirmationListOutput>('platform.confirmation.list', { limit }, opts)
}

/** 对话深链：定位到任务卡片（ADR-247）。 */
export function conversationTaskPath(conversationId: string, taskId?: string): string {
  const base = `/assistant/c/${encodeURIComponent(conversationId)}`
  return taskId ? `${base}?task=${encodeURIComponent(taskId)}` : base
}

/** 待我处理中一条助理项的去处。 */
export function pendingAssistantPath(it: Pick<PendingAssistantItem, 'conversationId' | 'taskId'>): string {
  return conversationTaskPath(it.conversationId, it.taskId)
}

/** 待确认的去处：助理发起的回到对话卡片，客户端发起的到确认页。 */
export function pendingConfirmationPath(
  c: Pick<PendingConfirmationItem, 'id' | 'source' | 'conversationId' | 'taskId'>,
): string {
  if (c.source === 'agent' && c.conversationId) return conversationTaskPath(c.conversationId, c.taskId)
  return `/confirm/${encodeURIComponent(c.id)}`
}

const TAB = /^[a-z][a-z0-9_-]{0,31}$/
const str = (v: unknown): string => asString(v, '')

/** 移动端也有的平台页面（其余页面在移动端不显示为链接）。 */
export const MOBILE_PAGES: ReadonlySet<string> = new Set(['assistant', 'confirm', 'todo'])

/**
 * 平台页面链接（ADR-245）→ 路由路径；不是平台页面链接或页面未知时返回 undefined。
 * 规则与后端 workflow.pageLinkPath 相同（共用 notification_links.json）。
 */
export function pageLinkPath(link: NotificationLink | null | undefined): string | undefined {
  if (!link || typeof link.page !== 'string') return undefined
  switch (link.page) {
    case 'assistant': {
      const conv = str(link.conversation)
      const task = str(link.task)
      if (conv) return conversationTaskPath(conv, task || undefined)
      if (task) return `/assistant/tasks/${encodeURIComponent(task)}`
      return '/assistant'
    }
    case 'confirm':
      return str(link.id) ? `/confirm/${encodeURIComponent(str(link.id))}` : '/todo'
    case 'todo':
      return '/todo'
    case 'me_usage':
      return '/me/usage'
    case 'me_tokens':
      return '/me/api-tokens'
    case 'admin_billing':
      return TAB.test(str(link.tab)) ? `/admin/billing?tab=${str(link.tab)}` : '/admin/billing'
    case 'admin_handover':
      return '/admin/handover'
    case 'admin_clients':
      return '/admin/oauth-clients'
    case 'admin_connectors':
      return '/admin/integrations/connectors'
    case 'assistant_files':
      return '/assistant/files'
    case 'assistant_routines':
      return '/assistant/routines'
  }
  return undefined
}

/**
 * 没有链接的旧通知按类别（与标题）推断去处（ADR-245）：助理任务 → 助理，审批 / 时限 → 待我处理，
 * 计费告警、令牌到期、工作区清理、离职交接按标题识别；推断不出时返回 null。
 */
export function inferNotificationLink(n: Pick<NotificationItem, 'kind' | 'title' | 'link'>): NotificationLink | null {
  if (n.link) return n.link
  switch (n.kind) {
    case 'agent_task':
    case 'agent_waiting':
      return { page: 'assistant' }
    case 'approval':
    case 'sla':
      return { page: 'todo' }
  }
  const t = n.title ?? ''
  if (/^用户计费账户/.test(t)) return { page: 'me_usage' }
  if (/^(组织|部门)计费账户/.test(t)) return { page: 'admin_billing' }
  if (/^API 令牌「.*」将在/.test(t)) return { page: 'me_tokens' }
  if (t === '工作区已按保留策略清理') return { page: 'assistant_files' }
  if (/^人员离职待交接/.test(t)) return { page: 'admin_handover' }
  return null
}
