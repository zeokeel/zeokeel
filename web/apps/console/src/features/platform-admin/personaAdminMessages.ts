// 「助理人设与组织守则」卡片（/admin/assistant，第 21.14 节，ADR-256、259）的文案；由 i18n.lazy.ts 合并。

export const personaAdminZhCN = {
  personaPolicy: {
    title: '助理人设与组织守则',
    desc: '为全员的助理设一个默认名字和默认守则；组织守则所有助理都必须遵守，员工不能修改。',
    defaultName: '默认名字',
    defaultNamePlaceholder: '不填则为「小舟」',
    defaultGuidelines: '默认守则模板',
    defaultGuidelinesHint: '员工没写自己的守则时使用；员工可以在此基础上修改。',
    orgGuidelines: '组织守则',
    orgGuidelinesHint: '例如「不得对外发送客户数据」。优先于员工守则；只能让助理更谨慎，不会放宽审批与权限。',
    save: '保存',
    saved: '已保存',
    stats: '记忆使用情况',
    statsHint: '只统计数量，管理员看不到任何员工的记忆内容。',
    statEmployees: '有记忆的员工',
    statLongTerm: '长期记忆条数',
    statDaily: '工作日志天数',
    statDisabled: '关闭了记忆的员工',
  },
}

export const personaAdminEnUS = {
  personaPolicy: {
    title: 'Assistant persona and organization rules',
    desc: "Set a default name and default guidelines for everyone's assistant. Organization rules apply to all assistants and cannot be changed by employees.",
    defaultName: 'Default name',
    defaultNamePlaceholder: 'Defaults to “小舟” when empty',
    defaultGuidelines: 'Default guidelines template',
    defaultGuidelinesHint: 'Used when an employee has not written their own; employees can start from it.',
    orgGuidelines: 'Organization rules',
    orgGuidelinesHint:
      'For example “never send customer data outside”. They override employee guidelines and only make the assistant more careful; approvals and permissions are never relaxed.',
    save: 'Save',
    saved: 'Saved',
    stats: 'Memory usage',
    statsHint: 'Counts only; administrators cannot see any employee’s memories.',
    statEmployees: 'Employees with memories',
    statLongTerm: 'Long-term memories',
    statDaily: 'Work-log days',
    statDisabled: 'Employees with memory off',
  },
}
