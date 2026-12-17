// 移动端待办与审批（规格第 12.6 节；能力见第 11.5 节，输出结构见 @zeokeel/api-client platform.ts）。
import { type AppItem, type ApprovalInstanceItem, type ApprovalView, initiatorName } from '@zeokeel/api-client'

export type ApprovalTab = 'tasks' | 'cc' | 'initiated' | 'participated' | 'delegated'
export const approvalTabs: readonly ApprovalTab[] = ['tasks', 'cc', 'initiated', 'participated', 'delegated']

const FLOW_TABS: readonly ApprovalTab[] = ['cc', 'delegated']

/** 页签标题的文案键（抄送我的、我委托的在 approvalFlow 下）。 */
export const tabKey = (tab: ApprovalTab) =>
  FLOW_TABS.includes(tab) ? `approvalFlow.tabs.${tab}` : `approval.tabs.${tab}`

/** 空状态文案键（说明为 <键>Hint）。 */
export const emptyKey = (tab: ApprovalTab) =>
  FLOW_TABS.includes(tab) ? `approvalFlow.empty.${tab}` : `approval.empty.${tab}`

const LIMIT = 50

/**
 * 各页签对应的能力与参数：我的待办 → list_tasks(pending)；我发起的 / 我参与的 → list_instances(initiated / involved)；
 * 我委托的 → list_tasks(delegated)。
 * 后端不支持游标分页，只取最近 LIMIT 条。
 */
export function approvalListRequest(
  app: string,
  tab: ApprovalTab,
): { capability: string; args: Record<string, unknown> } {
  const args: Record<string, unknown> =
    tab === 'tasks'
      ? { status: 'pending' }
      : tab === 'cc'
        ? { kind: 'cc' }
        : tab === 'delegated'
          ? { delegated: true }
          : { role: tab === 'initiated' ? 'initiated' : 'involved' }
  args.limit = LIMIT
  const tasks = tab === 'tasks' || tab === 'cc' || tab === 'delegated'
  return { capability: `${app}.approval.${tasks ? 'list_tasks' : 'list_instances'}`, args }
}

/** todoApps：参与待办汇总的应用（活动状态）；only 给出时只取该应用。 */
export function todoApps(apps: readonly AppItem[], only?: string | null): AppItem[] {
  return apps.filter((a) => a.status === 'active' && (!only || a.key === only))
}

export function todoTab(v: string | null | undefined): ApprovalTab {
  return (approvalTabs as readonly string[]).includes(v ?? '') ? (v as ApprovalTab) : 'tasks'
}

/** canDecide：当前用户在该实例上有待办任务，且实例仍在审批中。 */
export function canDecide(d: Pick<ApprovalView, 'myTaskId'> & { status: string }): boolean {
  return d.status === 'running' && typeof d.myTaskId === 'string' && d.myTaskId !== ''
}

/** 列表项的公共部分：待办任务（taskId，instanceId 指向实例）或审批实例（id 即实例 ID）。 */
export interface ListItemBase {
  id?: string
  taskId?: string
  instanceId?: string
  createdAt?: string
}

export interface MergedRow<T extends ListItemBase> {
  app: AppItem
  /** 列表中唯一的键：<应用>/<任务或实例 ID>。 */
  key: string
  instanceId: string
  item: T
}

const time = (s: string | undefined) => (s ? Date.parse(s) : Number.NEGATIVE_INFINITY)

/** mergeRows：多个应用的列表按发起时间倒序合并（没有时间的排在最后）。 */
export function mergeRows<T extends ListItemBase>(
  groups: ReadonlyArray<{ app: AppItem; items: readonly T[] }>,
): MergedRow<T>[] {
  return groups
    .flatMap((g) =>
      g.items.map((item) => ({
        app: g.app,
        key: `${g.app.key}/${item.taskId ?? item.id ?? ''}`,
        instanceId: item.instanceId ?? item.id ?? '',
        item,
      })),
    )
    .sort((a, b) => time(b.item.createdAt) - time(a.item.createdAt))
}

/**
 * recordApprovals：某条记录的审批实例。后端 <app>.approval.list_instances 不支持按记录过滤（缺口），
 * 由调用方取 initiated 与 involved 两份列表，这里合并去重、按 recordId 过滤并按时间倒序。
 */
export function recordApprovals<T extends Pick<ApprovalInstanceItem, 'id' | 'recordId' | 'createdAt'>>(
  lists: ReadonlyArray<readonly T[]>,
  recordId: string,
): T[] {
  const seen = new Map<string, T>()
  for (const l of lists) for (const x of l) if (x.recordId === recordId && !seen.has(x.id)) seen.set(x.id, x)
  return [...seen.values()].sort((a, b) => time(b.createdAt) - time(a.createdAt))
}

/** rowDescription：待办 / 审批列表行的说明"发起人 · 时间"；流程自动发起（系统用户）显示 systemLabel。 */
export function rowDescription(
  it: { initiatorId?: string | null; createdAt?: string },
  nameOf: (id: string | null | undefined) => string,
  systemLabel: string,
  formatAt: (iso: string) => string,
): string {
  return [initiatorName(it.initiatorId, nameOf, systemLabel), it.createdAt ? formatAt(it.createdAt) : '']
    .filter(Boolean)
    .join(' · ')
}
