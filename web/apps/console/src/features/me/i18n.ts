// 首屏文案（导航标签与入口页面用到的文案，ADR-215）；页面文案在 i18n.lazy.ts，随按需页面加载。
export const messages = {
  'zh-CN': {
    mcpConnect: { nav: '在其他 AI 工具中使用' },
    me: {
      security: '安全设置',
      preferences: '偏好设置',
      consents: '我的授权',
      delegate: '审批委托',
      apiTokens: 'API 令牌',
    },
    meBrowser: { nav: '我的浏览器' },
    meSkills: { nav: '我的技能' },
    meUsage: { nav: '用量' },
    meAutoRules: { nav: '助理自动执行规则' },
  },
  'en-US': {
    mcpConnect: { nav: 'Use in other AI tools' },
    me: {
      security: 'Security',
      preferences: 'Preferences',
      consents: 'My authorizations',
      delegate: 'Approval delegation',
      apiTokens: 'API tokens',
    },
    meBrowser: { nav: 'My browser' },
    meSkills: { nav: 'My skills' },
    meUsage: { nav: 'Usage' },
    meAutoRules: { nav: 'Assistant auto-run rules' },
  },
}
