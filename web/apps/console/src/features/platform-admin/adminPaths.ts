// 平台管理的地址与旧地址表（第 12.11.1 节，ADR-421）。routes.tsx 随首屏加载，本文件只放字符串常量，不放函数与组件
// （跳转逻辑在 legacyRedirect.ts / LegacyAdminRedirect.tsx，模型页签逻辑在 modelsTabs.ts，都按需加载；sourceGuards 检查）。

/** 登录方式：账号密码、飞书、钉钉、企业微信（含应用凭据与 "这份凭据还用于"）、单点登录、LDAP。 */
export const LOGIN_METHODS_PATH = '/admin/login-methods'
/** 模型与计费：模型（/admin/models）、计费与用量、部门用量三个页签。 */
export const MODELS_PATH = '/admin/models'
export const MODELS_BILLING_PATH = '/admin/models/billing'
export const MODELS_USAGE_PATH = '/admin/models/usage'

/** 旧地址（路由 path，不带前导 /）→ 新地址。旧书签与站内旧链接经跳转页到达，查询参数与锚点保留。 */
export const LEGACY_ADMIN_PATHS: Readonly<Record<string, string>> = {
  'admin/idp': LOGIN_METHODS_PATH,
  'admin/integrations/apps': LOGIN_METHODS_PATH,
  'admin/enterprise-apps': LOGIN_METHODS_PATH,
  'admin/ai': MODELS_PATH,
  'admin/billing': MODELS_BILLING_PATH,
  'admin/usage': MODELS_USAGE_PATH,
}
