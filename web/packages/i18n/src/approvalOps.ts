import type { Widen } from './widen.ts'

// 审批的异常处理（规格第 11.5.2 节第 7、9 条，第 12.3.7 节，ADR-110）：转交、加签、为挂起的审批指定审批人。
// 控制台与移动端共用。
export const approvalOpsZhCN = {
  approvalOps: {
    transfer: {
      action: '转交',
      title: '转交给其他人处理',
      hint: '转交后这条审批由对方处理，你不用再审批。',
      to: '转交给',
      comment: '转交说明',
      commentPlaceholder: '说明转交原因，对方会看到（选填）',
      submit: '确认转交',
      done: '已转交给 {{name}}',
    },
    addSigner: {
      action: '加签',
      title: '加签：请其他人也审批',
      hint: '在这一步之后增加一步审批，由你选的人审批；你自己的审批照常进行。',
      who: '加签人',
      mode: '审批方式',
      modeAll: '全部同意才通过',
      modeAny: '任一人同意即可',
      comment: '加签说明',
      commentPlaceholder: '说明需要对方把关的内容（选填）',
      submit: '确认加签',
      done: '已加签，{{count}} 人将在这一步之后审批',
    },
    reassign: {
      action: '指定审批人',
      title: '指定审批人',
      hint: '「{{step}}」这一步按规则没有找到审批人，指定后审批继续进行。',
      hintNoStep: '当前这一步按规则没有找到审批人，指定后审批继续进行。',
      who: '审批人',
      submit: '确认指定',
      done: '已指定审批人，审批继续进行',
    },
    suspended: {
      title: '审批已暂停：没有找到审批人',
      desc: '「{{step}}」这一步按规则没有可以审批的人，已通知应用管理员指定审批人。',
      descNoStep: '当前这一步按规则没有可以审批的人，已通知应用管理员指定审批人。',
      admin: '你是应用管理员，可以指定审批人让审批继续。',
    },
    problem: {
      empty: '请先选择人员',
      self: '不能转交给自己',
      initiator: '不能选择发起人（{{name}}）',
    },
    pick: '搜索姓名',
    pickMany: '搜索姓名，可选多人',
    picked: '已选 {{count}} 人',
    noMatch: '没有找到这个人',
    tabs: { suspended: '已挂起' },
    empty: {
      suspended: '没有挂起的审批',
      suspendedHint: '审批找不到审批人时会暂停并列在这里，指定审批人后继续',
    },
  },
}

export const approvalOpsEnUS: Widen<typeof approvalOpsZhCN> = {
  approvalOps: {
    transfer: {
      action: 'Transfer',
      title: 'Transfer to someone else',
      hint: 'After transferring, this approval is handled by the person you choose and no longer needs your decision.',
      to: 'Transfer to',
      comment: 'Note',
      commentPlaceholder: 'Why are you transferring it? They will see this (optional)',
      submit: 'Transfer',
      done: 'Transferred to {{name}}',
    },
    addSigner: {
      action: 'Add approver',
      title: 'Add approvers',
      hint: 'Adds one more approval step after this one for the people you choose; your own decision is still needed.',
      who: 'Approvers to add',
      mode: 'How they approve',
      modeAll: 'Everyone must approve',
      modeAny: 'Any one approval is enough',
      comment: 'Note',
      commentPlaceholder: 'What should they check? (optional)',
      submit: 'Add',
      done: 'Added — {{count}} people will approve after this step',
    },
    reassign: {
      action: 'Assign approver',
      title: 'Assign approver',
      hint: 'No approver was found for "{{step}}". Assign one to let the approval continue.',
      hintNoStep: 'No approver was found for the current step. Assign one to let the approval continue.',
      who: 'Approvers',
      submit: 'Assign',
      done: 'Approver assigned; the approval continues',
    },
    suspended: {
      title: 'Approval paused: no approver found',
      desc: 'Nobody matches the approver rule of "{{step}}". The app administrators have been notified to assign one.',
      descNoStep:
        'Nobody matches the approver rule of the current step. The app administrators have been notified to assign one.',
      admin: 'As an app administrator, you can assign an approver so the approval continues.',
    },
    problem: {
      empty: 'Choose someone first',
      self: 'You cannot transfer to yourself',
      initiator: 'The requester ({{name}}) cannot be chosen',
    },
    pick: 'Search by name',
    pickMany: 'Search by name; you can choose several',
    picked: '{{count}} selected',
    noMatch: 'No one found',
    tabs: { suspended: 'Paused' },
    empty: {
      suspended: 'No paused approvals',
      suspendedHint: 'Approvals that cannot find an approver pause here until you assign one',
    },
  },
}
