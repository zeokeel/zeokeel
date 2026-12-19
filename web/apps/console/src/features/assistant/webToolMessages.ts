// 联网工具（第 21.8.6 节，ADR-271～273）在对话中的文案：步骤标题与可展开的来源。由 i18n.lazy.ts 合并。

export const webToolZhCN = {
  assistantWeb: {
    searchTitle: '搜索：{{query}}（{{count}} 条结果）',
    fetchTitle: '读取网页：{{name}}',
    sources: '查看来源（{{count}}）',
    noSources: '没有找到结果',
    citations: '来源（{{count}}）',
    page: '查看网页',
    status: '状态 {{status}}',
    binary: '二进制文件（未直接读取）',
  },
}

export const webToolEnUS: typeof webToolZhCN = {
  assistantWeb: {
    searchTitle: 'Search: {{query}} ({{count}} results)',
    fetchTitle: 'Read page: {{name}}',
    sources: 'Sources ({{count}})',
    noSources: 'No results found',
    citations: 'Sources ({{count}})',
    page: 'Page details',
    status: 'Status {{status}}',
    binary: 'Binary file (not read directly)',
  },
}
