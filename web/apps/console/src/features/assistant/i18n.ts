// 首屏文案（导航标签、工作台首页说明，ADR-215；步骤状态 personalAssistant.toolStatus 在 @zeokeel/i18n 两端共用，ADR-290）；页面文案在 i18n.lazy.ts，随按需页面加载。
export const messages = {
  'zh-CN': {
    assistantWorkbench: {
      home: {
        not_configured: '助理暂不可用：管理员尚未配置 AI 模型。',
        disabled: '助理暂不可用：管理员已关闭个人助理。',
        unavailable: '助理暂时不可用。',
        prefLink: '修改默认首页',
      },
    },
    personalAssistant: {
      nav: '助理',
    },
  },
  'en-US': {
    assistantWorkbench: {
      home: {
        not_configured: 'Assistant unavailable: the administrator has not set up an AI model yet.',
        disabled: 'Assistant unavailable: the administrator has turned off the personal assistant.',
        unavailable: 'The assistant is temporarily unavailable.',
        prefLink: 'Change default home',
      },
    },
    personalAssistant: {
      nav: 'Assistant',
    },
  },
}
