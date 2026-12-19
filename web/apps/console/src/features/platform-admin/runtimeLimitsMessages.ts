// "运行环境" 页 "资源限额" 与员工 "资源限额" 抽屉文案（第 20.2.7 节，ADR-462）。由 i18n.lazy.ts 合并。

export const runtimeLimitsZhCN = {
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
