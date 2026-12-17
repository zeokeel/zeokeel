// 「回答反馈」卡片（/admin/assistant，第 21.3.4.5 节，ADR-331）的文案；由 i18n.lazy.ts 合并。

export const feedbackAdminZhCN = {
  feedbackStats: {
    title: '回答反馈',
    desc: '员工在对话里对助理回答点的赞和踩（近 {{days}} 天）。踩的原因可以用来改进技能和提示。',
    up: '有帮助',
    down: '没帮上忙',
    rate: '满意度',
    rateEmpty: '—',
    reasons: '踩的原因',
    recent: '最近的意见',
    empty: '近 {{days}} 天还没有员工评价过回答。',
    noRecent: '还没有带原因或说明的踩。',
    reason: {
      inaccurate: '不准确',
      incomplete: '没完成要求',
      verbose: '太啰嗦',
      unsafe: '不合适或不安全',
      other: '其他',
      none: '没选原因',
    },
    col: { at: '时间', user: '员工', question: '问题', reason: '原因', comment: '说明' },
  },
}

export const feedbackAdminEnUS: typeof feedbackAdminZhCN = {
  feedbackStats: {
    title: 'Answer feedback',
    desc: 'Thumbs up and down that employees gave the assistant’s answers (last {{days}} days). Reasons help improve skills and prompts.',
    up: 'Helpful',
    down: 'Not helpful',
    rate: 'Satisfaction',
    rateEmpty: '—',
    reasons: 'Reasons for thumbs down',
    recent: 'Recent comments',
    empty: 'No feedback in the last {{days}} days.',
    noRecent: 'No thumbs down with a reason or comment yet.',
    reason: {
      inaccurate: 'Inaccurate',
      incomplete: 'Didn’t do what was asked',
      verbose: 'Too long',
      unsafe: 'Inappropriate or unsafe',
      other: 'Other',
      none: 'No reason given',
    },
    col: { at: 'Time', user: 'Employee', question: 'Question', reason: 'Reason', comment: 'Comment' },
  },
}
