export type ApprovalTab = 'tasks' | 'cc' | 'initiated' | 'participated' | 'delegated' | 'suspended'

/** 所有人都有的页签；"已挂起"另按能力显示（visibleApprovalTabs）。 */
export const approvalTabs: readonly ApprovalTab[] = ['tasks', 'cc', 'initiated', 'participated', 'delegated']

/** 当前用户可见的页签：能指定审批人（<app>.approval.reassign，应用管理员）时最后加 "已挂起"（ADR-110）。 */
export function visibleApprovalTabs(app: string, caps: ReadonlySet<string> | undefined): ApprovalTab[] {
  return caps?.has(`${app}.approval.reassign`) ? [...approvalTabs, 'suspended'] : [...approvalTabs]
}

/** 任务类页签（列表项是任务，打开时用 instanceId）。 */
export const isTaskTab = (tab: ApprovalTab) => tab === 'tasks' || tab === 'cc' || tab === 'delegated'

const M3_TABS: readonly ApprovalTab[] = ['cc', 'delegated']

/** 页签标题的文案键（抄送我的、我委托的在 approvalFlow 下）。 */
export function approvalTabLabel(tab: ApprovalTab): string {
  if (tab === 'suspended') return 'approvalOps.tabs.suspended'
  return M3_TABS.includes(tab) ? `approvalFlow.tabs.${tab}` : `approval.tabs.${tab}`
}

/**
 * 页面标题的文案键：待办类页签（待我审批、抄送我的、我委托的）为 "我的待办"；我发起的、我参与的分别为
 * "我发起的审批"、"我参与的审批"，与导航内置项 my_approvals 的名称一致。
 */
export function approvalPageTitle(tab: ApprovalTab): string {
  if (tab === 'initiated') return 'approval.titleInitiated'
  if (tab === 'participated') return 'approval.titleParticipated'
  return 'approval.title'
}

/** 空状态文案键（说明文案为 <键>Hint）。 */
export function approvalEmptyKey(tab: ApprovalTab): string {
  if (tab === 'suspended') return 'approvalOps.empty.suspended'
  return M3_TABS.includes(tab) ? `approvalFlow.empty.${tab}` : `approval.empty.${tab}`
}

/** 地址中的 ?tab=：未知或缺省时为 "待我审批"（tasks）。 */
export function approvalTab(v: string | null | undefined): ApprovalTab {
  return ([...approvalTabs, 'suspended'] as readonly string[]).includes(v ?? '') ? (v as ApprovalTab) : 'tasks'
}

const LIMIT = 50

/**
 * "我的待办" 各页签对应的能力与参数：待我审批 → list_tasks(pending)；我发起的 / 我参与的 → list_instances(initiated / involved)；
 * 已挂起 → list_instances(all, suspended)（应用管理员）。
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
          : tab === 'suspended'
            ? { role: 'all', status: 'suspended' }
            : { role: tab === 'initiated' ? 'initiated' : 'involved' }
  args.limit = LIMIT
  return { capability: `${app}.approval.${isTaskTab(tab) ? 'list_tasks' : 'list_instances'}`, args }
}

// 系统用户与发起人显示名与移动端共用（@zeokeel/api-client system.ts）。
export { initiatorName, SYSTEM_USER_ID } from '@zeokeel/api-client'
