// "运行环境" 页 "资源限额" 与员工 "资源限额" 抽屉文案（第 20.2.7 节，ADR-462）。由 i18n.lazy.ts 合并。

export const runtimeLimitsZhCN = {
  runtimeConcurrency: {
    title: '同时执行数',
    intro:
      '每台服务器同时执行多少个员工的助理任务（对话、定时任务等，会用到助理电脑）。它不限制员工人数：所有员工都可以使用助理，超出的任务会排队，前面的任务完成后依次执行，员工的对话优先。',
    current: '当前',
    sourceAuto: '（自动）',
    sourceManual: '（手动设置）',
    auto: '自动：按本机内存的 80% 计算，每个任务约 1 GB（本机 {{gb}} GB → {{n}} 个）',
    manual: '手动设置',
    range: '{{min}}–{{max}} 个',
    note: '保存后几秒内生效，不用重启。调小时正在执行的任务不受影响，只是暂时不再开始新任务。没有手动设置过时（包括从老版本升级），一直按本机内存自动计算。',
  },
  runtimeLimits: {
    title: '资源限额',
    intro:
      '助理在员工的隔离环境（助理电脑）里执行命令时可以使用的资源。这里是全员默认值；个别员工需要更多或更少时，在「人员」里单独设置。',
    cpu: 'CPU',
    cpuDesc: '每条命令最多可用的处理器核数。下一条命令起生效。',
    memory: '内存',
    memoryDesc: '每条命令最多可用的内存。下一条命令起生效。',
    workspace: '工作区空间',
    workspaceDesc:
      '员工文件（/mnt/workspace）的上限，长期保留。调大立即生效；调小时如果已用超过新上限，暂不缩小并提示员工清理。',
    scratch: '会话临时空间',
    scratchDesc:
      '安装的软件、/tmp 等系统目录里的临时文件，会话结束或重置环境后清空。对新建或重置的会话生效；只有全员统一的值。',
    unitCores: '核',
    unitGB: 'GB',
    cpuMax: '本机最多 {{n}} 核',
    memoryMax: '本机最多 {{n}} GB',
    rangeGB: '{{min}}–{{max}} GB',
    invalid: '超出可设置的范围',
    save: '保存',
    saved: '已保存',
    userTitle: '资源限额',
    userIntro: '为这名员工单独设置助理电脑的资源。勾选「沿用默认」的项跟随全员默认值变化。',
    useDefault: '沿用默认',
    effective: '当前生效：{{v}}',
    clear: '全部恢复默认',
    clearConfirm: '三项都恢复为全员默认值？',
    cores: '{{n}} 核',
    gb: '{{n}} GB',
    uploadMax: '单个文件上传上限',
    uploadMaxDesc:
      '员工在「我的文件」和对话输入框里上传的单个文件最大多少（超过 2 MB 的文件分片上传，断网或刷新后可续传）。默认 1024 MB。',
  },
}

export const runtimeLimitsEnUS = {
  runtimeConcurrency: {
    title: 'Concurrent tasks',
    intro:
      'How many employees’ assistant tasks (chats, scheduled tasks and so on, which use the assistant computer) each server runs at the same time. This does not limit the number of employees: everyone can use the assistant, and extra tasks wait in a queue and run as earlier ones finish, with employee chats first.',
    current: 'Current',
    sourceAuto: '(automatic)',
    sourceManual: '(set manually)',
    auto: 'Automatic: 80% of this server’s memory, about 1 GB per task ({{gb}} GB → {{n}})',
    manual: 'Set manually',
    range: '{{min}}–{{max}}',
    note: 'Takes effect within seconds, no restart needed. Lowering it does not stop running tasks; new tasks just wait. Until it is set manually (including after upgrading from an older version), it is calculated from this server’s memory.',
  },
  runtimeLimits: {
    title: 'Resource limits',
    intro:
      'Resources the assistant can use when it runs commands in an employee’s isolated environment (assistant computer). These are the defaults for everyone; set individual limits for an employee under People.',
    cpu: 'CPU',
    cpuDesc: 'Maximum processor cores per command. Applies from the next command.',
    memory: 'Memory',
    memoryDesc: 'Maximum memory per command. Applies from the next command.',
    workspace: 'Workspace space',
    workspaceDesc:
      'Limit for the employee’s files (/mnt/workspace), kept long term. Increases apply immediately; if usage exceeds a lower limit, the space is not reduced and the employee is asked to clean up.',
    scratch: 'Session scratch space',
    scratchDesc:
      'Installed software and temporary files in system folders such as /tmp, cleared when the session ends or the environment is reset. Applies to new or reset sessions; one value for everyone.',
    unitCores: 'cores',
    unitGB: 'GB',
    cpuMax: 'Up to {{n}} cores on this server',
    memoryMax: 'Up to {{n}} GB on this server',
    rangeGB: '{{min}}–{{max}} GB',
    invalid: 'Out of the allowed range',
    save: 'Save',
    saved: 'Saved',
    userTitle: 'Resource limits',
    userIntro:
      'Set assistant computer resources for this employee. Items marked “Use default” follow the defaults for everyone.',
    useDefault: 'Use default',
    effective: 'In effect: {{v}}',
    clear: 'Restore all defaults',
    clearConfirm: 'Restore all three items to the defaults for everyone?',
    cores: '{{n}} cores',
    gb: '{{n}} GB',
    uploadMax: 'Maximum upload size per file',
    uploadMaxDesc:
      'Largest single file employees can upload in My files or the chat box (files over 2 MB upload in chunks and resume after a dropped connection or page reload). Default 1024 MB.',
  },
}
