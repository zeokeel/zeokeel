// 审批的异常处理（第 11.5.2 节第 7、9 条）：转交、加签（审批人本人）与为挂起的实例指定审批人（应用管理员）。
// 控制台与移动端共用：按能力与实例状态决定显示哪些操作，选人检查与调用参数。

/** 当前用户在审批详情中可用的异常处理操作。 */
export interface ApprovalOps {
  /** <app>.approval.transfer：把本人待办转给别人。 */
  transfer: boolean
  /** <app>.approval.add_signer：在当前步骤后加一步审批。 */
  addSigner: boolean
  /** <app>.approval.reassign：为挂起的实例指定审批人（应用管理员）。 */
  reassign: boolean
}

/**
 * approvalOps：转交、加签要求实例在审批中且本人有待办；指定审批人要求实例已挂起。
 * caps 为 /api/capabilities 的能力集合（未加载时全部不显示）；审批人本人等细节仍由后端判定。
 */
export function approvalOps(
  view: { status: string; myTaskId?: string | undefined },
  app: string,
  caps: ReadonlySet<string> | undefined,
): ApprovalOps {
  const has = (verb: string) => caps?.has(`${app}.approval.${verb}`) ?? false
  const mine = view.status === 'running' && !!view.myTaskId
  return {
    transfer: mine && has('transfer'),
    addSigner: mine && has('add_signer'),
    reassign: view.status === 'suspended' && has('reassign'),
  }
}

/** 转交对象的问题：未选、选了自己、选了发起人（后端同样拒绝，界面提前提示）。 */
export function transferProblem(
  to: string | undefined,
  initiatorId: string | null | undefined,
  userId: string,
): 'empty' | 'self' | 'initiator' | undefined {
  if (!to) return 'empty'
  if (to === userId) return 'self'
  if (initiatorId && to === initiatorId) return 'initiator'
  return undefined
}

/** 加签人 / 指定的审批人的问题：至少一人，不能包含发起人。 */
export function signersProblem(
  ids: readonly string[],
  initiatorId: string | null | undefined,
): 'empty' | 'initiator' | undefined {
  if (ids.length === 0) return 'empty'
  if (initiatorId && ids.includes(initiatorId)) return 'initiator'
  return undefined
}

const withComment = (args: Record<string, unknown>, comment: string) => {
  const c = comment.trim()
  if (c) args.comment = c
  return args
}

/** <app>.approval.transfer 的输入。 */
export function transferArgs(taskId: string, to: string, comment: string): Record<string, unknown> {
  return withComment({ taskId, to }, comment)
}

/** <app>.approval.add_signer 的输入：mode 为 all（全部同意）或 any（任一人同意）。 */
export function addSignerArgs(
  taskId: string,
  assignees: readonly string[],
  mode: 'all' | 'any',
  comment: string,
): Record<string, unknown> {
  return withComment({ taskId, assignees: [...new Set(assignees)], mode }, comment)
}

/** <app>.approval.reassign 的输入。 */
export function reassignArgs(id: string, assignees: readonly string[]): Record<string, unknown> {
  return { id, assignees: [...new Set(assignees)] }
}

/** 挂起在哪一步：当前步骤的标题；没有标题时为空串（界面不显示内部步骤名）。 */
export function suspendedStepTitle(d: {
  currentStep?: string | null | undefined
  steps: ReadonlyArray<{ name: string; title?: string | undefined }>
}): string {
  if (!d.currentStep) return ''
  return d.steps.find((s) => s.name === d.currentStep)?.title ?? ''
}
