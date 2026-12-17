import type { Widen } from './widen.ts'

// 文件工具（第 21.8.7 节，ADR-311～314）在对话中的文案：业务化步骤标题与可展开的差异 / 命中文件。桌面与手机端共用。

export const assistantFileToolsZhCN = {
  assistantFile: {
    readLines: '读取 {{name}}（第 {{start}}–{{end}} 行，共 {{total}} 行）',
    readAll: '读取 {{name}}（共 {{total}} 行）',
    readRows: '读取 {{name}}（第 {{start}}–{{end}} 行数据，共 {{total}} 行）',
    readSheetRows: '读取 {{name}} · {{sheet}}（第 {{start}}–{{end}} 行数据，共 {{total}} 行）',
    readPages: '读取 {{name}}（第 {{pages}} 页，共 {{total}} 页）',
    read: '读取 {{name}}',
    list: '列出工作区文件（{{count}} 个）',
    listPattern: '查找文件 {{query}}（{{count}} 个）',
    search: "在工作区搜索 '{{query}}'（{{count}} 处）",
    searchNone: "在工作区搜索 '{{query}}'（没有找到）",
    edited: '修改了 {{name}}（+{{added}} / −{{removed}} 行）',
    created: '新建了 {{name}}（{{added}} 行）',
    written: '重写了 {{name}}（+{{added}} / −{{removed}} 行）',
    showDiff: '查看改动',
    showHits: '查看命中的文件（{{count}}）',
    hitCount: '{{count}} 处',
    lineAt: '第 {{line}} 行',
  },
}

export const assistantFileToolsEnUS: Widen<typeof assistantFileToolsZhCN> = {
  assistantFile: {
    readLines: 'Read {{name}} (lines {{start}}–{{end}} of {{total}})',
    readAll: 'Read {{name}} ({{total}} lines)',
    readRows: 'Read {{name}} (rows {{start}}–{{end}} of {{total}})',
    readSheetRows: 'Read {{name}} · {{sheet}} (rows {{start}}–{{end}} of {{total}})',
    readPages: 'Read {{name}} (pages {{pages}} of {{total}})',
    read: 'Read {{name}}',
    list: 'Listed workspace files ({{count}})',
    listPattern: 'Found files {{query}} ({{count}})',
    search: "Searched workspace for '{{query}}' ({{count}} matches)",
    searchNone: "Searched workspace for '{{query}}' (no matches)",
    edited: 'Edited {{name}} (+{{added}} / −{{removed}} lines)',
    created: 'Created {{name}} ({{added}} lines)',
    written: 'Rewrote {{name}} (+{{added}} / −{{removed}} lines)',
    showDiff: 'Show changes',
    showHits: 'Show matching files ({{count}})',
    hitCount: '{{count}} matches',
    lineAt: 'line {{line}}',
  },
}
