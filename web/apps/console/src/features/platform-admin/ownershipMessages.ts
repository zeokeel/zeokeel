// 应用负责人、"接管应用"（ADR-235）与人员 "应用与角色"（ADR-239）的文案，由 i18n.lazy.ts 合并到平台管理的文案中。
export const ownershipZhCN = {
  appOwnership: {
    owners: '负责人',
    noOwner: '无负责人',
    ownerCount: '{{count}} 人',
    takeover: '接管应用',
    takeoverTitle: '接管应用「{{app}}」',
    takeoverHint:
      '被选中的人将成为这个应用的负责人：可以修改应用结构、管理全部成员、查看和修改全部数据。提交后需要你再次确认身份。',
    takeoverUser: '新的负责人',
    reason: '原因',
    reasonPlaceholder: '例如：原负责人已离职，由我临时接管',
    takeoverOk: '接管',
    takeoverDone: '已成为「{{app}}」的负责人',
    alreadyOwner: '此人已经是负责人',
    accessTitle: '应用与角色',
    accessHint: '此人在各应用中的角色，以及这些角色从哪里获得。',
    noApps: '此人不在任何应用的角色中',
    noRoleInApp: '不在这个应用的任何角色中',
  },
}

export const ownershipEnUS: typeof ownershipZhCN = {
  appOwnership: {
    owners: 'Owners',
    noOwner: 'No owner',
    ownerCount: '{{count}}',
    takeover: 'Take over',
    takeoverTitle: 'Take over “{{app}}”',
    takeoverHint:
      'The selected person becomes an owner of this app: they can change its structure, manage all members, and view and edit all data. You will be asked to confirm your identity.',
    takeoverUser: 'New owner',
    reason: 'Reason',
    reasonPlaceholder: 'e.g. The previous owner has left; I am taking over for now',
    takeoverOk: 'Take over',
    takeoverDone: 'You are now an owner of “{{app}}”',
    alreadyOwner: 'This person is already an owner',
    accessTitle: 'Apps and roles',
    accessHint: 'This person’s roles in each app and where they come from.',
    noApps: 'This person has no role in any app',
    noRoleInApp: 'No role in this app',
  },
}
