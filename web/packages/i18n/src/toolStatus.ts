// 助理步骤状态文案（personalAssistant.toolStatus.*，@zeokeel/api-client toolStatusKey 返回的键）：控制台与移动端共用（ADR-290）。

export const toolStatusZhCN = {
  personalAssistant: {
    toolStatus: {
      started: '进行中…',
      ok: '已完成',
      error: '调用失败',
      waitingUser: '等待你的回答',
      pendingConfirmation: '等待确认',
      pendingApproval: '等待审批',
      pendingIncomplete: '结果未确认（任务将阻塞）',
      skippedBudget: '已跳过（预算用尽）',
      skippedTruncated: '已跳过（输出截断）',
      skippedRefusal: '已跳过（模型拒绝）',
      skippedOther: '已跳过',
    },
  },
}

export const toolStatusEnUS = {
  personalAssistant: {
    toolStatus: {
      started: 'Running…',
      ok: 'Done',
      error: 'Call failed',
      waitingUser: 'Waiting for your answer',
      pendingConfirmation: 'Waiting for confirmation',
      pendingApproval: 'Waiting for approval',
      pendingIncomplete: 'Result unconfirmed (task will block)',
      skippedBudget: 'Skipped (budget exhausted)',
      skippedTruncated: 'Skipped (output truncated)',
      skippedRefusal: 'Skipped (model refused)',
      skippedOther: 'Skipped',
    },
  },
}
