// 首屏文案（导航标签与入口页面用到的文案，ADR-215）；页面文案在 i18n.lazy.ts，随按需页面加载。
export const messages = {
  'zh-CN': {
    connections: {
      title: '外部服务授权',
    },
    federation: {
      title: '外部服务',
    },
    myMcp: {
      title: '我的 MCP 连接',
      session: {
        button: '连接',
        title: '本次对话使用的 MCP 连接',
        hint: '关闭后，助理在这个对话里不会使用该连接',
        manage: '管理我的 MCP 连接',
        on: '已在本次对话中打开',
        off: '已在本次对话中关闭',
      },
    },
  },
  'en-US': {
    connections: {
      title: 'External service authorization',
    },
    federation: {
      title: 'External services',
    },
    myMcp: {
      title: 'My MCP connections',
      session: {
        button: 'Connections',
        title: 'MCP connections in this chat',
        hint: 'When off, the assistant will not use this connection in this chat',
        manage: 'Manage my MCP connections',
        on: 'Turned on for this chat',
        off: 'Turned off for this chat',
      },
    },
  },
}
