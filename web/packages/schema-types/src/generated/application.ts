/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface ApplicationResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Application";
  metadata: Metadata;
  spec: ApplicationSpec;
}
export interface Metadata {
  /**
   * api_name；同一应用、同一 kind 内唯一
   */
  name: string;
  /**
   * 稳定 ID；新建时可省略，保存草稿时由平台生成，此后不可修改
   */
  id?: string;
  /**
   * 默认语言的显示名
   */
  title: string;
  /**
   * 其他语言的显示名
   */
  titles?: Titles;
  /**
   * 说明；用于 MCP 工具描述
   */
  description?: string;
  labels?: {
    [k: string]: string | undefined;
  };
  /**
   * <api-group>/ 前缀保留给平台
   */
  annotations?: {
    [k: string]: string | undefined;
  };
}
export interface Titles {
  [k: string]: string | undefined;
}
export interface ApplicationSpec {
  /**
   * 默认 zh-CN
   */
  defaultLocale?: "zh-CN" | "en-US";
  /**
   * IANA 时区名
   */
  timezone: string;
  icon?: string;
  /**
   * v2：应用站点外观（第 12.12 节）；全部可选
   */
  branding?: Branding;
  mcp?: AppMCP;
  bi?: AppBI;
  recordHistory?: Toggle;
  retention?: Retention;
  /**
   * P1，第 11.7 节
   */
  webhooks?: Webhook[];
  /**
   * 默认工作日历（平台日历名），省略为 default
   */
  calendar?: string;
}
export interface Branding {
  /**
   * 站点标题与浏览器标签名；默认 metadata.title
   */
  title?: string;
  /**
   * data URI（image/png、image/webp、image/svg+xml），解码后 ≤ 48 KB；只以 <img> 显示，同时用作 favicon
   */
  logo?: string;
  /**
   * 主题色；默认设计系统主色 #3358D4
   */
  primaryColor?: string;
  /**
   * sidebar（左侧菜单）| top（顶部菜单）
   *
   * @default "sidebar"
   */
  navLayout?: "sidebar" | "top";
  /**
   * 站点首页：auto（Navigation 第一项）| todo（我的待办）| 本应用的 View 名
   *
   * @default "auto"
   */
  home?: string;
  /**
   * comfortable | compact；用户个人偏好优先
   *
   * @default "comfortable"
   */
  density?: "comfortable" | "compact";
  /**
   * 页脚纯文本，不解析链接与 HTML
   */
  footer?: string;
}
export interface AppMCP {
  /**
   * 默认 readonly（第 10.9.3 节）
   */
  stage?: "off" | "readonly" | "write_confirm" | "write";
  /**
   * 默认 progressive（第 10.9.1 节）
   */
  exposure?: "full" | "progressive";
  /**
   * 默认 human
   */
  approvalDecideConfirm?: "human" | "none";
  defaultRisk?: DefaultRisk;
}
export interface DefaultRisk {
  delete?: "low" | "medium" | "high" | "critical";
  bulk?: "low" | "medium" | "high" | "critical";
}
export interface AppBI {
  /**
   * 是否生成 app_<key>_bi 视图（P1）
   */
  enabled?: boolean;
}
export interface Toggle {
  enabled?: boolean;
}
export interface Retention {
  /**
   * 回收站保留天数，默认 30
   */
  trashDays?: number;
  /**
   * 改名后旧名作为别名保留的天数，默认 30
   */
  aliasDays?: number;
}
export interface Webhook {
  name: string;
  url: string;
  events: [string, ...string[]];
  secretRef: string;
}
