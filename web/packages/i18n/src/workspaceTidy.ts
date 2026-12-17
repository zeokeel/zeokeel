import type { Widen } from './widen.ts'

// 工作区整理（第 21.11.9 节，ADR-359～362）："我的文件"默认隐藏助理过程文件、一次性整理提示、对话里的过程文件折叠、
// 查看命令完整输出。桌面工作台与手机端共用。
export const workspaceTidyZhCN = {
  workspaceTidy: {
    hiddenBar: '已隐藏 {{count}} 个助理过程文件（脚本、临时数据等，是助理干活时留下的）',
    showAll: '显示全部',
    showingAll: '正在显示全部文件，助理过程文件已标出',
    hideProcess: '只看常规文件',
    processTag: '助理过程文件',
    processTagTip: '助理干活时留下的中间文件，你没有改过。不需要可以删除',
    cleanAll: '删除这些过程文件（{{count}} 个）',
    cleanConfirmTitle: '删除 {{count}} 个助理过程文件？',
    cleanConfirmDesc: '只删除标为"助理过程文件"的文件，你自己的文件和助理交给你的文件不受影响。删除后不能恢复。',
    cleaned: '已删除 {{count}} 个过程文件',
    cleanPartial: '已删除 {{ok}} 个，还有 {{failed}} 个没删掉，请稍后再试',
    tidyTitle: '工作区已整理',
    tidyDesc: '助理以前留下的 {{count}} 个过程文件已收起（没有删除），你的文件和助理交给你的文件都还在原处。',
    tidyReview: '查看并整理',
    tidyDismiss: '知道了',
    foldMore: '另有 {{count}} 个过程文件',
    foldHint: '助理干活时留下的中间文件，默认不显示',
    foldCollapse: '收起过程文件',
    foldLoading: '正在读取…',
    foldFailed: '读取失败，请稍后再试',
    viewFullOutput: '查看完整输出',
    presented: '交给你：{{name}}',
    locScratch: '助理草稿区（对话闲置 7 天后自动清理）',
    locRuns: '命令与网页的完整输出（30 天后自动清理）',
    fullOutputSaved: '输出较长，已完整保存',
    browserShowProcess: '显示助理过程文件（{{count}} 个）',
  },
}

export const workspaceTidyEnUS: Widen<typeof workspaceTidyZhCN> = {
  workspaceTidy: {
    hiddenBar: '{{count}} assistant working files hidden (scripts, temporary data and the like left while working)',
    showAll: 'Show all',
    showingAll: 'Showing all files; assistant working files are marked',
    hideProcess: 'Hide working files',
    processTag: 'Working file',
    processTagTip:
      'An intermediate file the assistant left while working; you have not changed it. Delete it if you do not need it',
    cleanAll: 'Delete these working files ({{count}})',
    cleanConfirmTitle: 'Delete {{count}} assistant working files?',
    cleanConfirmDesc:
      'Only files marked "Working file" are deleted. Your own files and files the assistant delivered are not affected. This cannot be undone.',
    cleaned: '{{count}} working files deleted',
    cleanPartial: '{{ok}} deleted, {{failed}} could not be deleted. Please try again later',
    tidyTitle: 'Your workspace has been tidied up',
    tidyDesc:
      '{{count}} working files the assistant left earlier are now hidden (not deleted). Your own files and delivered files stay where they were.',
    tidyReview: 'Review and tidy up',
    tidyDismiss: 'Got it',
    foldMore: '{{count}} more working files',
    foldHint: 'Intermediate files the assistant left while working; hidden by default',
    foldCollapse: 'Hide working files',
    foldLoading: 'Loading…',
    foldFailed: 'Could not load. Please try again later',
    viewFullOutput: 'View full output',
    presented: 'Delivered to you: {{name}}',
    locScratch: 'Assistant drafts (cleared 7 days after the conversation goes idle)',
    locRuns: 'Full command and web page output (cleared after 30 days)',
    fullOutputSaved: 'Long output, saved in full',
    browserShowProcess: 'Show assistant working files ({{count}})',
  },
}
