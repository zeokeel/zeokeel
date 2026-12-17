// AI 工作台的共享查询（会话列表、待处理汇总、浏览器连接状态、首屏示例），外壳、历史栏与首屏共用。

import { queryOptions, useQuery } from '@tanstack/react-query'
import { type ApiClient, type AppItemV2, listAssistantConversations, titlePollInterval } from '@zeokeel/api-client'
import { type UiManifest, useApiClient } from '@zeokeel/renderer'
import { byRecentActivity } from '@zeokeel/ui'
import { useApps } from '../../shared/apps.ts'
import { deviceListQuery } from '../../shared/browserDevices.ts'
import { useRecent } from '../../shared/recent.ts'
import { useTodoCount } from '../../shared/todoQueries.ts'
import { usePending } from '../pending/queries.ts'
import { useCapabilities } from '../useNav.ts'
import { pendingSummary, pendingSummaryFromMe } from './aiwork.ts'
import { CONVERSATION_LIST_KEY } from './useAssistantThread.ts'

const CONVERSATION_LIST_CAP = 'platform.assistant.conversation.list'

/**
 * 会话列表的查询参数：只有能调用 platform.assistant.conversation.list 的人才请求。
 * 全站一套外壳后（ADR-424），工作室、管理后台与不能用助理的员工也挂着外壳，不门控会请求到 404 / 403。
 */
export function conversationListQuery(client: ApiClient, caps: ReadonlySet<string> | undefined) {
  return queryOptions({
    queryKey: CONVERSATION_LIST_KEY,
    queryFn: ({ signal }) => listAssistantConversations(client, { limit: 30, signal }),
    enabled: caps?.has(CONVERSATION_LIST_CAP) ?? false,
    // 首轮完成后标题在后台生成：短时间内轮询直到标题就绪（ADR-333）
    refetchInterval: (q) => titlePollInterval(q.state.data?.items ?? []),
  })
}

/** 会话列表（历史栏、待处理提示共用同一查询）。 */
export function useConversationList() {
  const client = useApiClient()
  const caps = useCapabilities()
  return useQuery(conversationListQuery(client, caps))
}

/**
 * 待处理汇总（首屏与顶栏共用）：读 platform.me.pending（ADR-246）；旧后端没有该能力或读取失败时
 * 退回 "待办数 + 最后任务在等员工的对话"。
 */
export function usePendingSummary() {
  const me = usePending()
  const legacy = !me.isSuccess
  const todo = useTodoCount()
  const list = useConversationList()
  if (!legacy) return pendingSummaryFromMe(me.data)
  return pendingSummary({ todoOpen: todo.data?.open, conversations: list.data?.items ?? [] })
}

/** 员工可用的应用（正式版可访问），按最近使用排序：启动器、输入框 "应用"、首屏示例共用。 */
export function useWorkApps(): { apps: AppItemV2[]; pending: boolean } {
  const apps = useApps()
  const recent = useRecent()
  const list = byRecentActivity(
    ((apps.data ?? []) as AppItemV2[]).filter((a) => a.myAccess?.prod !== false),
    recent.items,
  )
  return { apps: list, pending: apps.isPending }
}

/** 浏览器连接状态正在首次读取（首页下一步建议等它读到再一次出齐）。 */
export function useBrowserLinkPending(): boolean {
  const client = useApiClient()
  const caps = useCapabilities()
  const can = caps?.has('platform.browser.device.list') ?? false
  const q = useQuery({ ...deviceListQuery(client), enabled: can, retry: false, staleTime: 30_000 })
  return can && q.isPending && q.fetchStatus === 'fetching'
}

export type BrowserLink = { kind: 'hidden' } | { kind: 'offline' } | { kind: 'online'; browser: string }

/** 浏览器连接状态（ADR-223）：管理员关闭、无权限或读取失败时不显示。 */
export function useBrowserLink(): BrowserLink {
  const client = useApiClient()
  const caps = useCapabilities()
  const can = caps?.has('platform.browser.device.list') ?? false
  const q = useQuery({ ...deviceListQuery(client), enabled: can, retry: false, staleTime: 30_000 })
  if (!can || !q.data?.enabled) return { kind: 'hidden' }
  const online = q.data.devices.find((d) => d.online)
  return online ? { kind: 'online', browser: online.browser } : { kind: 'offline' }
}

/** 清单中可读对象的显示名（按清单顺序）。 */
export function objectTitles(m: UiManifest | undefined): string[] {
  return Object.values(m?.objects ?? {})
    .map((o) => (typeof o.title === 'string' ? o.title : ''))
    .filter((x) => x !== '')
}
