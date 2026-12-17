// MCP Apps 页面文案（独立页面，不随 console 加载；在页面入口加入 i18n 实例）。
const zhCN = {
  mcpApp: {
    submit: '提交',
    approve: '同意',
    reject: '驳回',
    comment: '意见',
    waiting: '等待助手提供参数…',
    succeeded: '已完成',
    failed: '执行失败',
    hint: '在此提交与助手发起的调用相同，按你的权限执行并记录审计。',
    invalidConfig: '页面配置无效',
  },
}

const enUS: typeof zhCN = {
  mcpApp: {
    submit: 'Submit',
    approve: 'Approve',
    reject: 'Reject',
    comment: 'Comment',
    waiting: 'Waiting for the assistant to provide arguments…',
    succeeded: 'Done',
    failed: 'Failed',
    hint: 'Submitting here is the same as a call made by the assistant: it runs with your permissions and is audited.',
    invalidConfig: 'Invalid page configuration',
  },
}

export const mcpAppMessages = { 'zh-CN': zhCN, 'en-US': enUS }

interface I18nLike {
  addResourceBundle(lng: string, ns: string, resources: object, deep?: boolean, overwrite?: boolean): unknown
}

export function addMcpAppMessages(i18n: I18nLike): void {
  for (const [lng, res] of Object.entries(mcpAppMessages)) i18n.addResourceBundle(lng, 'translation', res, true, false)
}
