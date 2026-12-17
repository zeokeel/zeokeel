// 连接器页地址与锚点（第 23.5.7.1 节）。routes.tsx 随首屏加载，只引用本文件，不引用 connectors.ts（首屏预算）。

/** 员工页与锚点。 */
export const CONNECTORS_PATH = '/me/connectors'
export const WECHAT_ANCHOR = 'wechat'
export const CUSTOM_ANCHOR = 'custom'
/** 连接器页的微信卡片（侧栏不再单独显示微信，ADR-424）。 */
export const WECHAT_CARD_PATH = `${CONNECTORS_PATH}#${WECHAT_ANCHOR}`

/** 旧地址 /me/mcp-connections 的跳转目标：自定义连接组，保留查询参数（如 ?reauthorize=，ADR-380）。 */
export function legacyMcpTarget(search: string): string {
  return `${CONNECTORS_PATH}${search}#${CUSTOM_ANCHOR}`
}
