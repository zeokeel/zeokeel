import type { Widen } from './widen.ts'

// 多环境发布（ADR-097）：版本历史 "恢复到此版本"、部署环境标识。
export const releaseZhCN = {
  release: {
    rollback: '恢复到此版本',
    rollbackTitle: '恢复到版本 {{version}}',
    rollbackIntro: '将以版本 {{version}} 的内容生成一份待发布的修改。确认下面的变化后发布即可生效。',
    rollbackTrash: '此版本之后新增的字段与对象将移入回收站，{{days}} 天内可恢复；已有记录的数据不会回退。',
    rollbackReplace: '应用已有未发布的修改',
    rollbackReplaceHint: '恢复到版本 {{version}} 会覆盖这些未发布的修改，确定继续吗？',
    rollbackReplaceOk: '覆盖并继续',
    rollbackInvalid:
      '这个版本的内容在当前环境下有 {{count}} 个问题，不能直接发布。可以先保存为待发布的修改，在构建工作室中修正后再发布。',
    rollbackReplacesDraft: '应用已有未发布的修改，恢复后会被覆盖。',
    rollbackPublish: '恢复并发布',
    rollbackLater: '仅保存为待发布的修改',
    rollbackCancel: '取消',
    rollbackSaved: '已保存为待发布的修改，可随时在 "发布" 页面发布',
    published: '已开始发布',
    envBadge: '当前环境：{{label}}',
  },
}

export const releaseEnUS: Widen<typeof releaseZhCN> = {
  release: {
    rollback: 'Restore this version',
    rollbackTitle: 'Restore version {{version}}',
    rollbackIntro:
      'The content of version {{version}} becomes an unpublished change. Review the changes below and publish.',
    rollbackTrash:
      'Fields and objects added after this version move to the recycle bin and can be restored within {{days}} days; existing record data is not rolled back.',
    rollbackReplace: 'This app has unpublished changes',
    rollbackReplaceHint: 'Restoring version {{version}} replaces these unpublished changes. Continue?',
    rollbackReplaceOk: 'Replace and continue',
    rollbackInvalid:
      'This version has {{count}} problem(s) in the current environment and cannot be published directly. Save it as an unpublished change and fix it in the studio first.',
    rollbackReplacesDraft: 'This app has unpublished changes; restoring replaces them.',
    rollbackPublish: 'Restore and publish',
    rollbackLater: 'Save as unpublished change only',
    rollbackCancel: 'Cancel',
    rollbackSaved: 'Saved as an unpublished change; publish it any time from the Publish page',
    published: 'Publishing started',
    envBadge: 'Environment: {{label}}',
  },
}
