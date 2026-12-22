// 助理 "总是允许" 规则（第 21.8.5 节，ADR-264～266）的文案：确认卡上的 "总是允许…"、对话中的 "按你的规则自动执行"、
// 设置页「助理自动执行规则」与管理员卡片。由 i18n.lazy.ts 合并。

export const autoRuleZhCN = {
  autoRule: {
    action: '总是允许…',
    actionHint: '以后同类操作不再问你',
    formTitle: '以后这类操作直接执行',
    scopeLabel: '范围',
    scope: {
      object: '这类操作',
      capability: '仅这一个操作',
    },
    covers: '包括：{{list}}',
    daysLabel: '有效期',
    days: '{{count}} 天',
    note: '删除、高风险和需要你本人确认的操作仍会每次问你；定时任务里的操作不适用。可随时在「助理自动执行规则」里撤销。',
    save: '保存并执行',
    cancel: '取消',
    saved: '已设为总是允许，以后同类操作会直接执行',
    extended: '已有同样的规则，有效期已延长',
    applied: '按你的规则自动执行：{{title}}',
    appliedRule: '规则：{{label}}',
    revoke: '撤销规则',
    manage: '管理规则',
    revoked: '已撤销，下次会先问你',
    page: {
      title: '助理自动执行规则',
      subtitle:
        '你在确认卡上选过 "总是允许" 的操作。助理读过网页、文件等外部内容后，遇到这些操作会直接执行，并在对话里告诉你。',
      empty: '还没有规则。助理请你确认修改数据时，可以在确认卡上选 "总是允许…"。',
      paused: '管理员已暂停助理自动执行规则，规则暂不生效，助理会照常请你确认。',
      lowOnly: '管理员只允许低风险操作自动执行，中风险的操作会照常请你确认。',
      created: '设置于 {{time}}',
      expiresAt: '有效期至 {{time}}',
      expired: '已过期',
      noExpiry: '长期有效',
      lastUsed: '最近自动执行：{{time}}，共 {{count}} 次',
      neverUsed: '还没有自动执行过',
      hits: '查看记录',
      hitsTitle: '自动执行记录',
      hitsEmpty: '还没有自动执行记录',
      openConversation: '查看对话',
      revokeConfirm: '撤销后，助理遇到这类操作会重新请你确认。',
      remove: '删除',
    },
    reason: {
      disabled: '管理员已关闭助理自动执行规则',
      risk: '这个操作的风险级别不允许自动执行',
      always_confirm: '这类操作每次都需要你确认',
      decided: '这张确认卡已经处理过了',
      other: '这个操作现在不能设为总是允许',
    },
    admin: {
      title: '助理自动执行规则',
      intro:
        '员工可以在助理的确认卡上把低风险、中风险的修改操作设为 "总是允许"。删除、高风险、需要本人确认的操作与定时任务永远不适用。',
      enabled: '允许员工设置总是允许',
      maxRisk: '可自动执行的最高风险',
      risk: {
        low: '仅低风险',
        medium: '低风险和中风险',
      },
      stats: '目前 {{users}} 位员工设置了 {{rules}} 条生效中的规则',
      statsHint: '只显示数量，不显示规则内容。关闭或收紧后已有规则暂停生效，重新放开即恢复。',
      autoApprove: '助理免确认',
      autoApproveHint:
        '开启后员工自己的助理不再弹确认：网站授权、命令执行、修改业务数据、连接器发送、网页里的提交都直接执行，并照常写审计。外部系统委托的任务、应用要求人工确认的操作和审批流程不受影响。',
      saved: '已保存',
    },
  },
}

export const autoRuleEnUS = {
  autoRule: {
    action: 'Always allow…',
    actionHint: 'Stop asking for similar actions',
    formTitle: 'Run this kind of action directly from now on',
    scopeLabel: 'Scope',
    scope: {
      object: 'This kind of action',
      capability: 'Only this action',
    },
    covers: 'Includes: {{list}}',
    daysLabel: 'Valid for',
    days: '{{count}} days',
    note: 'Deletions, high-risk actions and actions that need your own confirmation will still ask every time; scheduled tasks are not covered. You can revoke rules anytime in "Assistant auto-run rules".',
    save: 'Save and run',
    cancel: 'Cancel',
    saved: 'Always allowed. Similar actions will run directly from now on',
    extended: 'A matching rule already exists; its validity was extended',
    applied: 'Ran automatically by your rule: {{title}}',
    appliedRule: 'Rule: {{label}}',
    revoke: 'Revoke rule',
    manage: 'Manage rules',
    revoked: 'Revoked. The assistant will ask you next time',
    page: {
      title: 'Assistant auto-run rules',
      subtitle:
        'Actions you set to "Always allow" on confirmation cards. After reading external content such as web pages or files, the assistant runs these directly and tells you in the conversation.',
      empty: 'No rules yet. When the assistant asks you to confirm a change, choose "Always allow…" on the card.',
      paused:
        'An administrator has paused auto-run rules. They have no effect for now and the assistant will ask as usual.',
      lowOnly:
        'An administrator only allows low-risk actions to run automatically; medium-risk actions will ask as usual.',
      created: 'Set on {{time}}',
      expiresAt: 'Valid until {{time}}',
      expired: 'Expired',
      noExpiry: 'No expiry',
      lastUsed: 'Last run automatically: {{time}}, {{count}} times in total',
      neverUsed: 'Not used yet',
      hits: 'View history',
      hitsTitle: 'Auto-run history',
      hitsEmpty: 'No auto-run history yet',
      openConversation: 'Open conversation',
      revokeConfirm: 'After revoking, the assistant will ask you again for this kind of action.',
      remove: 'Remove',
    },
    reason: {
      disabled: 'An administrator has turned off auto-run rules',
      risk: 'The risk level of this action does not allow automatic runs',
      always_confirm: 'This kind of action always needs your confirmation',
      decided: 'This confirmation has already been handled',
      other: 'This action cannot be always allowed right now',
    },
    admin: {
      title: 'Assistant auto-run rules',
      intro:
        'Employees can set low- and medium-risk changes to "Always allow" on the assistant\'s confirmation cards. Deletions, high-risk actions, actions requiring personal confirmation and scheduled tasks are never covered.',
      enabled: 'Let employees set "Always allow"',
      maxRisk: 'Highest risk that may run automatically',
      risk: {
        low: 'Low risk only',
        medium: 'Low and medium risk',
      },
      stats: '{{users}} employees currently have {{rules}} active rules',
      statsHint:
        'Only counts are shown, not rule contents. Turning off or tightening pauses existing rules; they resume when relaxed again.',
      autoApprove: 'Assistant acts without asking',
      autoApproveHint:
        'When on, an employee’s own assistant no longer asks for confirmation: site access, commands, business data changes, connector sends and in-page submits run directly and are still audited. Tasks delegated by external systems, actions an app marks for human confirmation, and approval workflows are unaffected.',
      saved: 'Saved',
    },
  },
}
