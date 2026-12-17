// AI 工作台外壳（左侧栏分区、"我的应用"、首屏应用卡片，第 21.3.3 节，ADR-287～288）的文案。
// 由 assistant/i18n.lazy.ts 合并。

export const shellZhCN = {
  aiShell: {
    rail: {
      label: '工作台侧栏',
      toggle: '收起或展开侧栏',
      pending: '{{count}} 件待我处理',
      more: '更多操作',
    },
    nav: {
      skills: '我的技能',
      knowledge: '知识库',
      connections: '我的连接',
      memory: '记忆',
      short: {
        pending: '待办',
        tasks: '任务',
        routines: '定时',
        files: '文件',
        skills: '技能',
        connections: '连接器',
        knowledge: '知识库',
        memory: '记忆',
      },
    },
    apps: {
      title: '我的应用',
      row: '应用（{{count}}）',
      search: '搜索应用',
      noMatch: '没有找到「{{q}}」',
      classic: '全部应用',
      empty: '还没有可以打开的应用',
      pin: '固定「{{name}}」',
      unpin: '取消固定「{{name}}」',
      todo: '{{count}} 件待办',
    },
    tools: {
      label: '工具',
      pending: '待我处理',
      pendingCount: '待我处理，{{count}} 件',
      pendingName: '待办：待我处理',
      pendingNameCount: '待办：{{count}} 件待我处理',
    },
    browser: {
      online: '浏览器已连接',
      onlineNamed: '浏览器已连接 · {{name}}',
      offline: '连接浏览器',
    },
    identity: {
      settings: '助理设置',
    },
    tasks: {
      filter: { label: '按状态筛选', all: '全部', active: '进行中', waiting: '等你处理', ended: '已结束' },
      filterEmpty: '没有符合条件的任务',
      external: '含外部内容',
      externalHint: '这个任务读过网页、文件或命令输出等外部内容，写操作需要你确认后才会执行。',
    },
    home: {
      title: '我的应用',
      all: '全部应用',
      todo: '{{count}} 件待办',
      visited: '最近访问 {{when}}',
      never: '还没打开过',
      ask: '问助理',
      askLabel: '让助理帮我处理「{{name}}」里的事（填入输入框，不会直接发送）',
    },
    ask: {
      todo: '帮我看看「{{name}}」里我的待办，按紧急程度排好',
      object: '查一下「{{name}}」里本周新增的{{object}}',
      generic: '在「{{name}}」里帮我',
    },
  },
}

export const shellEnUS = {
  aiShell: {
    rail: {
      label: 'Workspace sidebar',
      toggle: 'Collapse or expand the sidebar',
      pending: '{{count}} waiting for me',
      more: 'More actions',
    },
    nav: {
      skills: 'My skills',
      knowledge: 'Knowledge',
      connections: 'My connections',
      memory: 'Memory',
      short: {
        pending: 'To-do',
        tasks: 'Tasks',
        routines: 'Schedule',
        files: 'Files',
        skills: 'Skills',
        connections: 'Connect',
        knowledge: 'Library',
        memory: 'Memory',
      },
    },
    apps: {
      title: 'My apps',
      row: 'Apps ({{count}})',
      search: 'Search apps',
      noMatch: 'No apps match “{{q}}”',
      classic: 'All apps',
      empty: 'No apps you can open yet',
      pin: 'Pin “{{name}}”',
      unpin: 'Unpin “{{name}}”',
      todo: '{{count}} to-dos',
    },
    tools: {
      label: 'Tools',
      pending: 'Waiting for me',
      pendingCount: 'Waiting for me, {{count}}',
      pendingName: 'To-do: waiting for me',
      pendingNameCount: 'To-do: {{count}} waiting for me',
    },
    browser: {
      online: 'Browser connected',
      onlineNamed: 'Browser connected · {{name}}',
      offline: 'Connect a browser',
    },
    identity: {
      settings: 'Assistant settings',
    },
    tasks: {
      filter: { label: 'Filter by status', all: 'All', active: 'In progress', waiting: 'Needs you', ended: 'Finished' },
      filterEmpty: 'No tasks match',
      external: 'External content',
      externalHint:
        'This task read external content (web pages, files or command output); writes run only after you confirm.',
    },
    home: {
      title: 'My apps',
      all: 'All apps',
      todo: '{{count}} to-dos',
      visited: 'Last opened {{when}}',
      never: 'Not opened yet',
      ask: 'Ask assistant',
      askLabel: 'Ask the assistant about “{{name}}” (fills the input, does not send)',
    },
    ask: {
      todo: 'Go through my to-dos in “{{name}}” and sort them by urgency',
      object: 'Show the {{object}} added this week in “{{name}}”',
      generic: 'In “{{name}}”, help me ',
    },
  },
}
