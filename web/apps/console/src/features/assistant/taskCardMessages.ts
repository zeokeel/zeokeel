// 任务卡的派出关系、后台命令、定时等待与撤销授权（ADR-473、476、481）文案。由 i18n.lazy.ts 合并。

export const taskCardZhCN = {
  taskCard: {
    spawnedBy: '由另一个任务派出的后台任务',
    openParent: '查看派出它的任务',
    spawnedTitle: '派出的后台任务（{{count}}）',
    shellTitle: '后台命令（{{count}}）',
    shellStatus: {
      running: '运行中',
      done: '已结束',
      killed: '已终止',
      lost: '已丢失',
    },
    shellWaitBadge: '任务等它结束',
    shellStarted: '开始 {{at}}',
    shellDeadline: '最晚 {{at}} 结束',
    shellEnded: '结束 {{at}}',
    timerWait: '定时等待：将在 {{at}} 自动继续',
    shellWait: '正在等待后台命令结束，结束后自动继续',
    grantTitle: '操作授权',
    grantActive: '这次指令下的低风险写操作不再逐次确认，授权到 {{at}} 为止',
    grantRevoked: '授权已撤销：之后这个任务里的写操作都会先请你确认',
    grantExpired: '授权已过期：之后这个任务里的写操作都会先请你确认',
    revoke: '撤销授权',
    revokeConfirmTitle: '撤销这个任务的操作授权？',
    revokeConfirmDesc: '撤销后，助理在这个任务里的写操作都会先弹确认卡。',
    revokeDone: '已撤销授权',
  },
}

export const taskCardEnUS: typeof taskCardZhCN = {
  taskCard: {
    spawnedBy: 'Background task started by another task',
    openParent: 'Open the task that started it',
    spawnedTitle: 'Background tasks started ({{count}})',
    shellTitle: 'Background commands ({{count}})',
    shellStatus: {
      running: 'Running',
      done: 'Finished',
      killed: 'Stopped',
      lost: 'Lost',
    },
    shellWaitBadge: 'Task waits for it',
    shellStarted: 'Started {{at}}',
    shellDeadline: 'Ends by {{at}}',
    shellEnded: 'Ended {{at}}',
    timerWait: 'Scheduled wait: continues automatically at {{at}}',
    shellWait: 'Waiting for a background command to finish; continues automatically',
    grantTitle: 'Action authorization',
    grantActive: 'Low-risk writes under this instruction run without asking each time, until {{at}}',
    grantRevoked: 'Authorization revoked: writes in this task will ask you first',
    grantExpired: 'Authorization expired: writes in this task will ask you first',
    revoke: 'Revoke authorization',
    revokeConfirmTitle: 'Revoke this task’s authorization?',
    revokeConfirmDesc: 'After revoking, every write the assistant makes in this task shows a confirmation card first.',
    revokeDone: 'Authorization revoked',
  },
}
