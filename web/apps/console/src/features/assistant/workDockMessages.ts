// 输入框上方的计划栏、顶栏的子任务与后台命令按钮和面板（ADR-501），以及对话里 "派出子任务" 步骤下的子任务列表文案。由 i18n.lazy.ts 合并。

export const workDockZhCN = {
  workDock: {
    plan: '计划',
    panelTitle: '子任务与后台命令',
    planProgress: '已完成 {{done}}/{{total}}',
    expand: '展开',
    collapse: '收起',
    subtasks: '子任务 {{count}}',
    jobs: '后台命令 {{count}}',
    activeCount: '{{count}} 进行中',
    openTask: '查看过程',
    noSummary: '还没有结论',
    state: {
      queued: '排队中',
      active: '进行中',
      done: '已完成',
      failed: '失败',
      cancelled: '已取消',
    },
  },
}

export const workDockEnUS: typeof workDockZhCN = {
  workDock: {
    plan: 'Plan',
    panelTitle: 'Subtasks and background commands',
    planProgress: '{{done}}/{{total}} done',
    expand: 'Expand',
    collapse: 'Collapse',
    subtasks: 'Subtasks {{count}}',
    jobs: 'Background commands {{count}}',
    activeCount: '{{count}} in progress',
    openTask: 'View steps',
    noSummary: 'No conclusion yet',
    state: {
      queued: 'Queued',
      active: 'In progress',
      done: 'Done',
      failed: 'Failed',
      cancelled: 'Cancelled',
    },
  },
}
