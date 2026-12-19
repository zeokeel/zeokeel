// 系统状态页健康卡文案（ADR-248），由 i18n.lazy.ts 合并到平台管理的文案中。
export const healthZhCN = {
  systemHealth: {
    title: '助理与运行环境',
    card: { assistant: '助理任务', billing: '模型与计费', runtime: '运行环境（助理电脑）' },
    status: { ok: '正常', degraded: '需要关注', off: '未启用' },
    fact: {
      running: '执行中',
      waiting: '等员工处理',
      blocked24h: '24 小时内卡住',
      failed24h: '24 小时失败',
      done24h: '24 小时完成',
      mode: '计费方式',
      active: '使用中的会话',
      failed15m: '15 分钟内启动失败',
      disk: '磁盘配额',
    },
    mode: {
      enforced: '超预算拦截',
      metering: '只记录用量，不拦截',
      diskHard: '硬限制（员工看到的就是配额）',
      diskSoft: '软限制',
    },
    note: {
      diskSoft:
        '磁盘配额为软限制：员工可能在命令执行期间短暂超出上限，助理电脑里看到的磁盘大小也不是配额。在服务器上执行 zeokeel runtime doctor 查看如何改为硬限制。',
    },
    reason: {
      assistantOff: 'AI 模型还没有启用或配置，员工暂时用不了助理。',
      assistantBlocked: '近 24 小时卡住的任务较多，常见原因是模型服务不稳定、等待确认超时或运行环境中断。',
      billingProblem: '计费拦截已开启，但前置设置不完整，部分调用会被拒绝。',
      runtimeOff: '助理电脑未启用：助理不能执行命令，其余功能不受影响。',
      runtimeFailed: '最近有会话运行环境启动失败，请在服务器上执行 zeokeel runtime doctor 按提示处置。',
    },
    action: { assistant: '查看助理就绪情况', billing: '前往模型与计费', runtime: '查看运行环境', ai: '前往模型与计费' },
    ops: {
      title: '运维检查',
      overall: { success: '正常', warning: '需要关注', error: '有错误', neutral: '提示' },
      checkStatus: { ok: '正常', info: '提示', warning: '警告', error: '错误' },
      failedTitle: '近 24 小时最终失败的任务',
      failedEmpty: '近 24 小时没有最终失败的任务',
      kind: '任务类型',
      queue: '队列',
      finishedAt: '失败时间',
      lastError: '最后一次错误',
      jobsLink: '查看后台任务',
    },
  },
}

export const healthEnUS: typeof healthZhCN = {
  systemHealth: {
    title: 'Assistant & runtime',
    card: { assistant: 'Assistant tasks', billing: 'Models & billing', runtime: 'Runtime (assistant computer)' },
    status: { ok: 'OK', degraded: 'Needs attention', off: 'Not enabled' },
    fact: {
      running: 'Running',
      waiting: 'Waiting for people',
      blocked24h: 'Stuck (24h)',
      failed24h: 'Failed (24h)',
      done24h: 'Done (24h)',
      mode: 'Billing mode',
      active: 'Active sessions',
      failed15m: 'Failed to start (15 min)',
      disk: 'Disk quota',
    },
    mode: {
      enforced: 'Block over budget',
      metering: 'Record usage only',
      diskHard: 'Hard limit (what employees see is the quota)',
      diskSoft: 'Soft limit',
    },
    note: {
      diskSoft:
        'Disk quota is a soft limit: employees may briefly exceed it while a command runs, and the disk size shown on the assistant computer is not the quota. Run zeokeel runtime doctor on the server to enable the hard limit.',
    },
    reason: {
      assistantOff: 'The AI model is not enabled or configured yet, so employees cannot use the assistant.',
      assistantBlocked:
        'Many tasks got stuck in the last 24 hours. Common causes: unstable model service, confirmation timeouts or runtime interruptions.',
      billingProblem: 'Budget enforcement is on but setup is incomplete, so some calls will be rejected.',
      runtimeOff: 'The assistant computer is not enabled: commands are unavailable, everything else works.',
      runtimeFailed:
        'Some session runtimes failed to start recently. Run zeokeel runtime doctor on the server and follow its advice.',
    },
    action: {
      assistant: 'Check assistant readiness',
      billing: 'Go to models & billing',
      runtime: 'View runtimes',
      ai: 'Go to models & billing',
    },
    ops: {
      title: 'Operations checks',
      overall: { success: 'OK', warning: 'Needs attention', error: 'Errors', neutral: 'Info' },
      checkStatus: { ok: 'OK', info: 'Info', warning: 'Warning', error: 'Error' },
      failedTitle: 'Jobs that finally failed (24h)',
      failedEmpty: 'No jobs finally failed in the last 24 hours',
      kind: 'Job type',
      queue: 'Queue',
      finishedAt: 'Failed at',
      lastError: 'Last error',
      jobsLink: 'View background jobs',
    },
  },
}
